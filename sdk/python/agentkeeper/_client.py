import threading
import time
from typing import Callable, Optional

import grpc

from agentkeeper._embedded import EmbeddedDaemon
from agentkeeper.v1 import agentkeeper_pb2 as pb
from agentkeeper.v1 import agentkeeper_pb2_grpc as stubs

from agentkeeper._convert import (
    agent_info_from_pb,
    card_to_pb,
    check_result_from_pb,
    election_state_from_pb,
    lease_from_pb,
    policy_from_pb,
    policy_to_pb,
    task_from_pb,
    watch_event_from_pb,
)
from agentkeeper._types import (
    AgentCard,
    AgentInfo,
    CheckResult,
    ElectionState,
    Lease,
    Policy,
    PolicyEffect,
    Task,
    TaskStatus,
    WatchEvent,
)


class Subscription:
    """Handle returned by client.watch() and client.watch_election().

    Call cancel() to stop receiving events and clean up the background thread.
    Can also be used as a context manager::

        with client.watch(["agent."], on_event):
            time.sleep(60)  # receive events for 60 seconds
    """

    def __init__(self, thread: threading.Thread, call) -> None:
        self._thread = thread
        self._call = call

    def cancel(self) -> None:
        self._call.cancel()
        self._thread.join(timeout=2)

    def __enter__(self) -> "Subscription":
        return self

    def __exit__(self, *_) -> None:
        self.cancel()


class AgentHandle:
    """Returned by AgentKeeperClient.register(). Manages heartbeat lifecycle.

    Use as a context manager for automatic deregistration on exit::

        with client.register("my-agent", ...) as agent:
            print(agent.agent_id)
    """

    def __init__(
        self,
        agent_id: str,
        ttl: int,
        registry_stub: stubs.RegistryServiceStub,
    ) -> None:
        self._agent_id = agent_id
        self._stub = registry_stub
        self._stop = threading.Event()
        self._thread = threading.Thread(
            target=self._heartbeat_loop,
            args=(ttl,),
            daemon=True,
            name=f"agentkeeper-heartbeat-{agent_id[:8]}",
        )
        self._thread.start()

    @property
    def agent_id(self) -> str:
        return self._agent_id

    def deregister(self) -> None:
        self._stop.set()
        self._stub.Deregister(pb.DeregisterRequest(agent_id=self._agent_id))

    def __enter__(self) -> "AgentHandle":
        return self

    def __exit__(self, *_) -> None:
        self.deregister()

    def _heartbeat_loop(self, ttl: int) -> None:
        interval = max(1, ttl // 2)
        while not self._stop.wait(timeout=interval):
            try:
                self._stub.Heartbeat(pb.HeartbeatRequest(agent_id=self._agent_id))
            except grpc.RpcError:
                pass


class LeaseHandle:
    """Returned by AgentKeeperClient.acquire_lease() when acquired=True.

    Use as a context manager for automatic release on exit::

        lease = client.acquire_lease("task:123", agent_id)
        if lease:
            with lease:
                do_work()
    """

    def __init__(self, lease: Lease, lease_stub: stubs.LeaseServiceStub) -> None:
        self._lease = lease
        self._stub = lease_stub

    @property
    def lease(self) -> Lease:
        return self._lease

    def renew(self, ttl: Optional[int] = None) -> Lease:
        req = pb.RenewLeaseRequest(
            task_id=self._lease.task_id,
            agent_id=self._lease.holder_agent_id,
            token=pb.FencingToken(value=self._lease.token),
        )
        if ttl is not None:
            req.ttl_seconds = ttl
        resp = self._stub.RenewLease(req)
        self._lease = lease_from_pb(resp.lease)
        return self._lease

    def release(self) -> None:
        self._stub.ReleaseLease(
            pb.ReleaseLeaseRequest(
                task_id=self._lease.task_id,
                agent_id=self._lease.holder_agent_id,
                token=pb.FencingToken(value=self._lease.token),
            )
        )

    def __enter__(self) -> "LeaseHandle":
        return self

    def __exit__(self, *_) -> None:
        self.release()


class AgentKeeperClient:
    """Client for the AgentKeeper daemon.

    Connects to a running daemon over gRPC. All four services (Registry,
    Lease, Election, Entitlements) are accessible through this single object.

    Basic usage::

        client = AgentKeeperClient(host="localhost", port=7070)

        with client.register("scraper", "Fetches web pages", "1.0.0",
                             tools=["browser"]) as agent:
            lease = client.acquire_lease("task:scrape-1", agent.agent_id)
            if lease:
                with lease:
                    do_scraping()
    """

    def __init__(self, host: str = "localhost", port: int = 7070) -> None:
        self._channel = grpc.insecure_channel(f"{host}:{port}")
        self._registry = stubs.RegistryServiceStub(self._channel)
        self._lease = stubs.LeaseServiceStub(self._channel)
        self._election = stubs.ElectionServiceStub(self._channel)
        self._entitlements = stubs.EntitlementsServiceStub(self._channel)
        self._task = stubs.TaskServiceStub(self._channel)
        self._daemon: Optional[EmbeddedDaemon] = None

    @classmethod
    def embedded(
        cls,
        binary: Optional[str] = None,
        port: Optional[int] = None,
        data_dir: Optional[str] = None,
    ) -> "AgentKeeperClient":
        """Start a daemon subprocess and return a client connected to it.

        The daemon is shut down automatically when client.close() is called or
        the context manager exits. Useful for local development and tests —
        no separate daemon process needed::

            with AgentKeeperClient.embedded() as client:
                with client.register("my-agent", ...) as agent:
                    ...

        binary:   explicit path to the agentkeeper binary. If omitted, the SDK
                  searches AGENTKEEPER_BIN, PATH, then ./daemon/agentkeeper.
        port:     port for the daemon to listen on. A free port is chosen
                  automatically if omitted.
        data_dir: directory for JSON persistence files. When set, policies and
                  agent registrations survive daemon restarts. When omitted,
                  state is in-memory only (default — good for tests).
        """
        daemon = EmbeddedDaemon(binary=binary, port=port, data_dir=data_dir)
        daemon.start()
        client = cls(host="127.0.0.1", port=daemon.port)
        client._daemon = daemon
        return client

    def close(self) -> None:
        self._channel.close()
        if self._daemon is not None:
            self._daemon.stop()
            self._daemon = None

    def __enter__(self) -> "AgentKeeperClient":
        return self

    def __exit__(self, *_) -> None:
        self.close()

    # ── Registry ──────────────────────────────────────────────────────────────

    def register(
        self,
        name: str,
        description: str,
        version: str,
        tools: list[str] | None = None,
        metadata: dict[str, str] | None = None,
        ttl: int = 30,
    ) -> AgentHandle:
        """Register an agent and start the background heartbeat.

        Returns an AgentHandle. Use as a context manager to ensure the agent
        is deregistered when the block exits.
        """
        card = AgentCard(
            name=name,
            description=description,
            version=version,
            tools=tools or [],
            metadata=metadata or {},
        )
        resp = self._registry.Register(
            pb.RegisterRequest(card=card_to_pb(card), ttl_seconds=ttl)
        )
        return AgentHandle(
            agent_id=resp.agent_id,
            ttl=ttl,
            registry_stub=self._registry,
        )

    def get_agent(self, agent_id: str) -> AgentInfo:
        resp = self._registry.GetAgent(pb.GetAgentRequest(agent_id=agent_id))
        return agent_info_from_pb(resp.agent)

    def find(
        self,
        query: str = "",
        tools: list[str] | None = None,
        limit: int = 10,
    ) -> list[AgentInfo]:
        """Find ALIVE agents, ranked by semantic similarity to query.

        tools is a hard filter — returned agents must have ALL listed tools.
        """
        resp = self._registry.Find(
            pb.FindRequest(query=query, tools=tools or [], limit=limit)
        )
        return [agent_info_from_pb(a) for a in resp.agents]

    # ── Lease ─────────────────────────────────────────────────────────────────

    def acquire_lease(
        self,
        task_id: str,
        agent_id: str,
        ttl: int = 60,
    ) -> Optional[LeaseHandle]:
        """Try to acquire an exclusive lease for task_id.

        Returns a LeaseHandle if acquired, None if another agent already holds
        the lease. Use as a context manager for automatic release::

            lease = client.acquire_lease("task:123", agent.agent_id)
            if lease:
                with lease:
                    do_work()
        """
        resp = self._lease.AcquireLease(
            pb.AcquireLeaseRequest(
                task_id=task_id,
                agent_id=agent_id,
                ttl_seconds=ttl,
            )
        )
        if not resp.acquired:
            return None
        return LeaseHandle(lease_from_pb(resp.lease), self._lease)

    # ── Election ──────────────────────────────────────────────────────────────

    def campaign(self, group: str, agent_id: str) -> ElectionState:
        """Register agent_id as a candidate in the named election group.

        Returns the current ElectionState immediately. Idempotent — calling
        again while already a candidate is a no-op.
        """
        resp = self._election.Campaign(
            pb.CampaignRequest(group=group, agent_id=agent_id)
        )
        return election_state_from_pb(resp.state)

    def resign(self, group: str, agent_id: str) -> None:
        """Remove agent_id from the candidate set, triggering re-election."""
        self._election.Resign(pb.ResignRequest(group=group, agent_id=agent_id))

    # ── Entitlements ──────────────────────────────────────────────────────────

    def set_policy(
        self,
        id: str,
        subject: str,
        action: str,
        resource: str,
        effect: PolicyEffect,
    ) -> Policy:
        """Create or replace a policy by id."""
        policy = Policy(
            id=id, subject=subject, action=action,
            resource=resource, effect=effect,
        )
        resp = self._entitlements.SetPolicy(
            pb.SetPolicyRequest(policy=policy_to_pb(policy))
        )
        return policy_from_pb(resp.policy)

    def delete_policy(self, id: str) -> None:
        self._entitlements.DeletePolicy(pb.DeletePolicyRequest(id=id))

    def list_policies(self, subject_prefix: str = "") -> list[Policy]:
        resp = self._entitlements.ListPolicies(
            pb.ListPoliciesRequest(subject_prefix=subject_prefix)
        )
        return [policy_from_pb(p) for p in resp.policies]

    def check_policy(
        self,
        subject: str,
        action: str,
        resource: str,
    ) -> CheckResult:
        resp = self._entitlements.CheckPolicy(
            pb.CheckPolicyRequest(subject=subject, action=action, resource=resource)
        )
        return check_result_from_pb(resp)

    # ── Task Service ──────────────────────────────────────────────────────────

    def create_task(
        self,
        type: str,
        input: bytes = b"",
        required_tools: list[str] | None = None,
        max_retries: int = 0,
        ttl: int = 60,
    ) -> Task:
        """Enqueue a new task in PENDING state."""
        resp = self._task.CreateTask(
            pb.CreateTaskRequest(
                type=type,
                input=input,
                required_tools=required_tools or [],
                max_retries=max_retries,
                ttl_seconds=ttl,
            )
        )
        return task_from_pb(resp.task)

    def claim_task(self, agent_id: str) -> Task:
        """Block until a PENDING task matching the agent's tools is available.

        Returns the claimed Task. The caller must then call complete_task or
        fail_task when done — failure to do so will let the lease expire and
        the task will be automatically requeued.
        """
        resp = self._task.ClaimTask(pb.ClaimTaskRequest(agent_id=agent_id))
        return task_from_pb(resp.task)

    def complete_task(self, task_id: str, agent_id: str, output: bytes = b"") -> None:
        """Mark a claimed task as COMPLETED and store the output payload."""
        self._task.CompleteTask(
            pb.CompleteTaskRequest(task_id=task_id, agent_id=agent_id, output=output)
        )

    def fail_task(self, task_id: str, agent_id: str, reason: str = "") -> None:
        """Record a task failure. Requeues to PENDING if retries remain, else DEAD."""
        self._task.FailTask(
            pb.FailTaskRequest(task_id=task_id, agent_id=agent_id, reason=reason)
        )

    def get_task(self, task_id: str) -> Task:
        """Return the full Task record. Works for any status."""
        resp = self._task.GetTask(pb.GetTaskRequest(task_id=task_id))
        return task_from_pb(resp.task)

    def list_tasks(self, status: Optional[TaskStatus] = None) -> list[Task]:
        """Return all tasks, optionally filtered by status."""
        pb_status = pb.TASK_STATUS_UNSPECIFIED
        if status is not None:
            from agentkeeper._convert import _TASK_STATUS_TO_PB
            pb_status = _TASK_STATUS_TO_PB.get(status, pb.TASK_STATUS_UNSPECIFIED)
        resp = self._task.ListTasks(pb.ListTasksRequest(status=pb_status))
        return [task_from_pb(t) for t in resp.tasks]

    # ── Event Bus ─────────────────────────────────────────────────────────────

    def watch(
        self,
        topics: list[str],
        callback: Callable[[WatchEvent], None],
    ) -> Subscription:
        """Subscribe to Event Bus topics. Calls callback in a background thread.

        topics is a list of prefix strings — "agent." matches agent.registered,
        agent.died, agent.unreachable. An empty list subscribes to all topics.

        Returns a Subscription. Call cancel() or use as a context manager to
        stop receiving events::

            sub = client.watch(["agent.died", "lease.expired"], handle_event)
            # ... later ...
            sub.cancel()
        """
        call = self._registry.Watch(pb.WatchRequest(topics=topics))

        def _run() -> None:
            try:
                for event in call:
                    callback(watch_event_from_pb(event))
            except grpc.RpcError:
                pass

        thread = threading.Thread(target=_run, daemon=True,
                                  name="agentkeeper-watch")
        thread.start()
        return Subscription(thread, call)

    def watch_election(
        self,
        group: str,
        callback: Callable[[ElectionState], None],
    ) -> Subscription:
        """Subscribe to leadership changes for a named election group.

        Calls callback every time the leader changes for group. The callback
        receives an ElectionState with the new leader_agent_id and term.

        Returns a Subscription. Call cancel() or use as a context manager::

            def on_change(state):
                if state.leader_agent_id == my_agent_id:
                    become_active()
                else:
                    become_standby()

            sub = client.watch_election("orchestrator:pipeline-A", on_change)
        """
        call = self._election.WatchElection(pb.WatchElectionRequest(group=group))

        def _run() -> None:
            try:
                for event in call:
                    state_msg = pb.ElectionState()
                    if event.payload.Is(pb.ElectionState.DESCRIPTOR):
                        event.payload.Unpack(state_msg)
                        callback(election_state_from_pb(state_msg))
            except grpc.RpcError:
                pass

        thread = threading.Thread(target=_run, daemon=True,
                                  name=f"agentkeeper-watch-election-{group}")
        thread.start()
        return Subscription(thread, call)
