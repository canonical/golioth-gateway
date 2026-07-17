"""Launch a component subprocess, capture its output to a log, and stop it
cleanly.
"""
import subprocess
from pathlib import Path


class Proc:
    def __init__(self, name, cmd, *, env=None, log_dir=None):
        self.name = name
        self.cmd = list(cmd)
        self.env = env
        self.log_dir = Path(log_dir) if log_dir else None
        self._proc = None
        self._log = None
        self._log_path = None

    def start(self) -> "Proc":
        if self.log_dir is not None:
            self.log_dir.mkdir(parents=True, exist_ok=True)
            self._log_path = self.log_dir / f"{self.name}.log"
            self._log = open(self._log_path, "wb")
            stdout = self._log
        else:
            stdout = subprocess.DEVNULL
        try:
            self._proc = subprocess.Popen(
                self.cmd, env=self.env, stdout=stdout, stderr=subprocess.STDOUT,
            )
        except OSError:
            if self._log is not None:
                self._log.close()
                self._log = None
            raise
        return self

    def is_running(self) -> bool:
        return self._proc is not None and self._proc.poll() is None

    @property
    def returncode(self):
        return None if self._proc is None else self._proc.returncode

    def stop(self, *, grace=5.0) -> None:
        try:
            if self._proc is not None and self._proc.poll() is None:
                self._proc.terminate()
                try:
                    self._proc.wait(timeout=grace)
                except subprocess.TimeoutExpired:
                    self._proc.kill()
                    self._proc.wait(timeout=grace)
        finally:
            if self._log is not None:
                self._log.close()
                self._log = None

    def log_tail(self, n=50) -> str:
        if self._log_path is None or not self._log_path.exists():
            return "(no log captured)"
        lines = self._log_path.read_text(errors="replace").splitlines()
        return "\n".join(lines[-n:])
