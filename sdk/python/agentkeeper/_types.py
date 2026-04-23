from dataclasses import dataclass, field
from datetime import datetime
from enum import Enum
from typing import Optional


class AgentStatus(str, Enum):
    ALIVE = "ALIVE"
    UNREACHABLE = "UNREACHABLE"
    DEAD = "DEAD"


class PolicyEffect(str, Enum):
    ALLOW = "ALLOW"
    DENY = "DENY"


@dataclass
class AgentCard:
    name: str
    description: str
    version: str
    tools: list[str] = field(default_factory=list)
    metadata: dict[str, str] = field(default_factory=dict)


@dataclass
class AgentInfo:
    agent_id: str
    card: AgentCard
    status: AgentStatus
    registered_at: datetime
    last_heartbeat_at: datetime


@dataclass
class Lease:
    task_id: str
    holder_agent_id: str
    token: int
    acquired_at: datetime
    expires_at: datetime


@dataclass
class ElectionState:
    group: str
    leader_agent_id: str
    term: int
    elected_at: Optional[datetime]


@dataclass
class Policy:
    id: str
    subject: str
    action: str
    resource: str
    effect: PolicyEffect


@dataclass
class CheckResult:
    allowed: bool
    reason: str


@dataclass
class WatchEvent:
    topic: str
    sequence: int
    timestamp: datetime
    payload: "AgentInfo | Lease | ElectionState | None"
