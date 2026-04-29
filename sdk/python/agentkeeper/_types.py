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


class TaskStatus(str, Enum):
    PENDING = "PENDING"
    CLAIMED = "CLAIMED"
    COMPLETED = "COMPLETED"
    FAILED = "FAILED"
    DEAD = "DEAD"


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
class Task:
    id: str
    type: str
    status: TaskStatus
    input: bytes = field(default_factory=bytes)
    output: bytes = field(default_factory=bytes)
    required_tools: list[str] = field(default_factory=list)
    max_retries: int = 0
    retry_count: int = 0
    claimed_by_agent_id: str = ""
    failure_reason: str = ""
    created_at: Optional[datetime] = None
    claimed_at: Optional[datetime] = None
    completed_at: Optional[datetime] = None


@dataclass
class WatchEvent:
    topic: str
    sequence: int
    timestamp: datetime
    payload: "AgentInfo | Lease | ElectionState | None"
