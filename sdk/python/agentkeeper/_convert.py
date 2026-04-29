from datetime import datetime, timezone

from agentkeeper.v1 import agentkeeper_pb2 as pb

from agentkeeper._types import (
    AgentCard,
    AgentInfo,
    AgentStatus,
    CheckResult,
    ElectionState,
    Lease,
    Policy,
    PolicyEffect,
    Task,
    TaskStatus,
    WatchEvent,
)

_TASK_STATUS_MAP = {
    pb.TASK_STATUS_PENDING:   TaskStatus.PENDING,
    pb.TASK_STATUS_CLAIMED:   TaskStatus.CLAIMED,
    pb.TASK_STATUS_COMPLETED: TaskStatus.COMPLETED,
    pb.TASK_STATUS_FAILED:    TaskStatus.FAILED,
    pb.TASK_STATUS_DEAD:      TaskStatus.DEAD,
}

_TASK_STATUS_TO_PB = {v: k for k, v in _TASK_STATUS_MAP.items()}

_STATUS_MAP = {
    pb.AGENT_STATUS_ALIVE: AgentStatus.ALIVE,
    pb.AGENT_STATUS_UNREACHABLE: AgentStatus.UNREACHABLE,
    pb.AGENT_STATUS_DEAD: AgentStatus.DEAD,
}

_EFFECT_TO_PB = {
    PolicyEffect.ALLOW: pb.POLICY_EFFECT_ALLOW,
    PolicyEffect.DENY: pb.POLICY_EFFECT_DENY,
}

_EFFECT_FROM_PB = {v: k for k, v in _EFFECT_TO_PB.items()}


def _ts(proto_ts) -> datetime:
    return proto_ts.ToDatetime(tzinfo=timezone.utc)


def _ts_opt(proto_ts) -> datetime | None:
    if proto_ts is None or (proto_ts.seconds == 0 and proto_ts.nanos == 0):
        return None
    return _ts(proto_ts)


def card_to_pb(card: AgentCard) -> pb.AgentCard:
    return pb.AgentCard(
        name=card.name,
        description=card.description,
        version=card.version,
        tools=card.tools,
        metadata=card.metadata,
    )


def agent_info_from_pb(proto: pb.AgentInfo) -> AgentInfo:
    c = proto.card
    return AgentInfo(
        agent_id=proto.agent_id,
        card=AgentCard(
            name=c.name,
            description=c.description,
            version=c.version,
            tools=list(c.tools),
            metadata=dict(c.metadata),
        ),
        status=_STATUS_MAP.get(proto.status, AgentStatus.DEAD),
        registered_at=_ts(proto.registered_at),
        last_heartbeat_at=_ts(proto.last_heartbeat_at),
    )


def lease_from_pb(proto: pb.Lease) -> Lease:
    return Lease(
        task_id=proto.task_id,
        holder_agent_id=proto.holder_agent_id,
        token=proto.token.value,
        acquired_at=_ts(proto.acquired_at),
        expires_at=_ts(proto.expires_at),
    )


def election_state_from_pb(proto: pb.ElectionState) -> ElectionState:
    return ElectionState(
        group=proto.group,
        leader_agent_id=proto.leader_agent_id,
        term=proto.term,
        elected_at=_ts_opt(proto.elected_at),
    )


def policy_to_pb(policy: Policy) -> pb.Policy:
    return pb.Policy(
        id=policy.id,
        subject=policy.subject,
        action=policy.action,
        resource=policy.resource,
        effect=_EFFECT_TO_PB[policy.effect],
    )


def policy_from_pb(proto: pb.Policy) -> Policy:
    return Policy(
        id=proto.id,
        subject=proto.subject,
        action=proto.action,
        resource=proto.resource,
        effect=_EFFECT_FROM_PB.get(proto.effect, PolicyEffect.DENY),
    )


def task_from_pb(proto: pb.Task) -> Task:
    return Task(
        id=proto.id,
        type=proto.type,
        status=_TASK_STATUS_MAP.get(proto.status, TaskStatus.PENDING),
        input=bytes(proto.input),
        output=bytes(proto.output),
        required_tools=list(proto.required_tools),
        max_retries=proto.max_retries,
        retry_count=proto.retry_count,
        claimed_by_agent_id=proto.claimed_by_agent_id,
        failure_reason=proto.failure_reason,
        created_at=_ts_opt(proto.created_at),
        claimed_at=_ts_opt(proto.claimed_at),
        completed_at=_ts_opt(proto.completed_at),
    )


def check_result_from_pb(proto: pb.CheckPolicyResponse) -> CheckResult:
    return CheckResult(allowed=proto.allowed, reason=proto.reason)


def watch_event_from_pb(proto: pb.Event) -> WatchEvent:
    payload = None
    if proto.payload.Is(pb.AgentInfo.DESCRIPTOR):
        msg = pb.AgentInfo()
        proto.payload.Unpack(msg)
        payload = agent_info_from_pb(msg)
    elif proto.payload.Is(pb.Lease.DESCRIPTOR):
        msg = pb.Lease()
        proto.payload.Unpack(msg)
        payload = lease_from_pb(msg)
    elif proto.payload.Is(pb.ElectionState.DESCRIPTOR):
        msg = pb.ElectionState()
        proto.payload.Unpack(msg)
        payload = election_state_from_pb(msg)

    return WatchEvent(
        topic=proto.topic,
        sequence=proto.sequence_number,
        timestamp=_ts(proto.occurred_at),
        payload=payload,
    )
