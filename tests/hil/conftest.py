"""HIL harness fixtures.

The rig runs a single component — pouch-gateway — on the bench host, pointed at
the real Golioth Pouch endpoint (gw.golioth.io). We use Golioth's REST API to
verify the uplink landed rather than trusting the gateway's own logs.

Secrets default from the environment so the pytest invocation stays free of
credentials; every one is also settable as a flag.
"""

import base64
import os
import shutil
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path

import pytest

_HIL_ROOT = Path(__file__).resolve().parent
sys.path.insert(0, str(_HIL_ROOT))  # make `harness` importable when run from anywhere

from harness.golioth import DEFAULT_API_URL, Golioth  # noqa: E402
from harness.proc import Proc  # noqa: E402

DEFAULT_POUCH_SERVER = "https://gw.golioth.io"


def pytest_addoption(parser):
    g = parser.getgroup("hil")
    g.addoption(
        "--peripheral-mac",
        default=os.environ.get("HIL_PERIPHERAL_MAC"),
        help="BLE MAC of the advertising Pouch device (required)",
    )
    g.addoption(
        "--gateway-bin",
        default="pouch-gateway",
        help="Path to the prebuilt pouch-gateway binary",
    )
    g.addoption(
        "--gateway-cert",
        default=os.environ.get("HIL_GATEWAY_CERT"),
        help="PEM file: the gateway's mTLS client certificate",
    )
    g.addoption(
        "--gateway-key",
        default=os.environ.get("HIL_GATEWAY_KEY"),
        help="PEM file: the gateway's mTLS private key",
    )
    g.addoption(
        "--pouch-server",
        default=os.environ.get("HIL_POUCH_SERVER", DEFAULT_POUCH_SERVER),
        help="Pouch endpoint the gateway forwards to",
    )
    g.addoption(
        "--golioth-api-key",
        default=os.environ.get("GOLIOTH_API_KEY"),
        help="Golioth REST API key, used to verify the uplink arrived",
    )
    g.addoption(
        "--golioth-project",
        default=os.environ.get("GOLIOTH_PROJECT"),
        help="Golioth project ID",
    )
    g.addoption(
        "--golioth-api-url",
        default=os.environ.get("GOLIOTH_API_URL", DEFAULT_API_URL),
        help="Golioth REST API base URL",
    )
    g.addoption(
        "--golioth-device",
        default=os.environ.get("GOLIOTH_DEVICE"),
        help="Golioth device name (the cert CN) whose uplink to watch for (required)",
    )
    g.addoption(
        "--uplink-timeout",
        type=float,
        default=240.0,
        help="Seconds to wait for an uplink to reach Golioth. Must exceed "
        "the device's sync interval.",
    )


@dataclass
class Gateway:
    """A running pouch-gateway, plus what a failing test needs to explain itself."""

    proc: Proc
    peripheral_mac: str
    log_path: Path

    def log_tail(self, n=60):
        return self.proc.log_tail(n)

    def died(self):
        return not self.proc.is_running()


def _pem_b64(path, what):
    raw = Path(path).read_bytes()
    if not raw.lstrip().startswith(b"-----BEGIN"):
        raise pytest.UsageError(
            f"{what} at {path} is not PEM. The gateway takes base64-encoded PEM; "
            f"convert DER with e.g. `openssl x509 -inform der -in {path} -outform pem`."
        )
    return base64.b64encode(raw).decode()


def _bluetoothctl(*args):
    """Best-effort bluetoothctl."""
    try:
        subprocess.run(
            ["bluetoothctl", *args], timeout=10, capture_output=True, check=False
        )
    except (OSError, subprocess.SubprocessError):
        pass


def _reject_competing_gateway(gateway_bin):
    """A second gateway on the same host steals the BLE link mid-session."""
    name = Path(gateway_bin).name
    try:
        found = subprocess.run(
            ["pgrep", "-x", name], capture_output=True, timeout=10, check=False
        )
    except (OSError, subprocess.SubprocessError):
        return  # no pgrep: not worth failing the run over
    pids = found.stdout.decode().split()
    if pids:
        raise pytest.UsageError(
            f"another {name} is already running (pid {', '.join(pids)}). Two gateways "
            f"contend for the same peer and both sessions fail. Stop it first: "
            f"kill {' '.join(pids)}"
        )


@pytest.fixture(scope="session")
def golioth(request):
    """Golioth REST client."""
    opt = request.config.getoption
    api_key, project = opt("--golioth-api-key"), opt("--golioth-project")
    if not api_key or not project:
        pytest.skip(
            "--golioth-api-key/--golioth-project (or GOLIOTH_API_KEY/GOLIOTH_PROJECT) not set"
        )
    return Golioth(api_key, project, api_url=opt("--golioth-api-url"))


@pytest.fixture
def gateway(request, tmp_path):
    """pouch-gateway running against the real Pouch endpoint, talking to the bench device."""
    opt = request.config.getoption
    mac = opt("--peripheral-mac")
    cert, key = opt("--gateway-cert"), opt("--gateway-key")
    if not mac:
        pytest.skip("--peripheral-mac (or HIL_PERIPHERAL_MAC) not set; no bench device")
    if not cert or not key:
        pytest.skip(
            "--gateway-cert/--gateway-key (or HIL_GATEWAY_CERT/HIL_GATEWAY_KEY) not set"
        )

    gateway_bin = opt("--gateway-bin")
    if shutil.which(gateway_bin) is None:
        raise pytest.UsageError(f"gateway binary not found: {gateway_bin}")
    _reject_competing_gateway(gateway_bin)

    log_dir = tmp_path / "logs"
    # Start from a shell env scrubbed of GATEWAY_*, so a stray export (e.g. an
    # old GATEWAY_INSECURE_TLS=true) cannot leak into the gateway under test.
    env = {k: v for k, v in os.environ.items() if not k.startswith("GATEWAY_")}
    env.update(
        GATEWAY_SERVER_ADDRESS=opt("--pouch-server"),
        GATEWAY_SERVER_DEVICE_CERT_PATH=".g/device-cert",
        GATEWAY_SERVER_UPLINK_PATH=".g/pouch",
        GATEWAY_CRT_PEM_B64=_pem_b64(cert, "gateway certificate"),
        GATEWAY_KEY_PEM_B64=_pem_b64(key, "gateway key"),
        GATEWAY_BLE_TARGET_MACS=mac,
        GATEWAY_BLE_PASSKEY_MODE="auto",
        LOG_LEVEL="debug",
    )

    proc = Proc("gateway", [gateway_bin], env=env, log_dir=log_dir).start()
    try:
        yield Gateway(proc=proc, peripheral_mac=mac, log_path=log_dir / "gateway.log")
    finally:
        proc.stop()
        _bluetoothctl("disconnect", mac)
