import os
import shutil
import socket
import subprocess
import sys
import time


def _find_binary(explicit_path: str | None) -> str:
    """Locate the agentkeeper daemon binary.

    Resolution order:
    1. explicit_path argument
    2. AGENTKEEPER_BIN environment variable
    3. 'agentkeeper' on PATH
    4. ./daemon/agentkeeper[.exe]  (dev layout, relative to cwd)
    """
    candidates = []

    if explicit_path:
        candidates.append(explicit_path)

    env_path = os.environ.get("AGENTKEEPER_BIN")
    if env_path:
        candidates.append(env_path)

    on_path = shutil.which("agentkeeper")
    if on_path:
        candidates.append(on_path)

    exe = ".exe" if sys.platform == "win32" else ""
    # dev layout: project root relative to cwd
    candidates.append(os.path.join(os.getcwd(), "daemon", f"agentkeeper{exe}"))
    # dev layout: project root relative to this file (sdk/python/agentkeeper/_embedded.py → ../../..)
    pkg_dir = os.path.dirname(os.path.abspath(__file__))
    project_root = os.path.normpath(os.path.join(pkg_dir, "..", "..", ".."))
    candidates.append(os.path.join(project_root, "daemon", f"agentkeeper{exe}"))

    for path in candidates:
        if os.path.isfile(path) and os.access(path, os.X_OK):
            return path

    raise FileNotFoundError(
        "agentkeeper binary not found. Either:\n"
        "  - Set AGENTKEEPER_BIN to the binary path\n"
        "  - Add agentkeeper to your PATH\n"
        "  - Run from the project root (daemon/agentkeeper must exist)\n"
        "  - Pass binary= to AgentKeeperClient.embedded()"
    )


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _wait_ready(host: str, port: int, timeout: float = 10.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            with socket.create_connection((host, port), timeout=0.1):
                return
        except OSError:
            time.sleep(0.05)
    raise TimeoutError(
        f"agentkeeper daemon did not start on {host}:{port} within {timeout}s"
    )


class EmbeddedDaemon:
    """Manages a daemon subprocess for embedded mode.

    Not instantiated directly — use AgentKeeperClient.embedded().
    """

    def __init__(
        self,
        binary: str | None = None,
        port: int | None = None,
        data_dir: str | None = None,
    ) -> None:
        self._binary = _find_binary(binary)
        self._port = port or _free_port()
        self._data_dir = data_dir
        self._process: subprocess.Popen | None = None

    @property
    def port(self) -> int:
        return self._port

    def start(self) -> None:
        cmd = [self._binary, f"--addr=0.0.0.0:{self._port}"]
        if self._data_dir:
            cmd.append(f"--data-dir={self._data_dir}")
        self._process = subprocess.Popen(
            cmd,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        _wait_ready("127.0.0.1", self._port)

    def stop(self) -> None:
        if self._process and self._process.poll() is None:
            self._process.terminate()
            try:
                self._process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self._process.kill()
        self._process = None
