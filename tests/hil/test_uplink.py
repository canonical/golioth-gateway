"""End-to-end HIL test: a real Pouch uplink from the bench device travels over
BLE through pouch-gateway and lands in Golioth.

Needs bench hardware and Golioth credentials; the fixtures skip without them.
"""
import time

import pytest

from harness.golioth import GoliothError

pytestmark = pytest.mark.hil

POLL_INTERVAL = 5.0


@pytest.fixture
def device_id(request, golioth):
    """Golioth ID of the device whose uplink we watch for."""
    name = request.config.getoption("--golioth-device")
    if not name:
        pytest.skip("--golioth-device (or GOLIOTH_DEVICE) not set")
    return golioth.device_id(name)


@pytest.fixture
def stream_baseline(golioth, device_id):
    """Identities of the newest records before the gateway starts.

    Freshness is set membership, not timestamp comparison, so clocks never
    enter into it.
    """
    return {_key(r) for r in golioth.stream_recent(device_id=device_id)}


@pytest.fixture
def gateway(stream_baseline, gateway):
    """The conftest gateway, guaranteed to start after the baseline snapshot —
    otherwise an uplink that lands during setup is mistaken for pre-existing data.
    """
    return gateway


def _key(record):
    return record.get("time"), record.get("deviceId")


def _fresh(records, baseline):
    return [r for r in records if _key(r) not in baseline]


def test_uplink_reaches_golioth(golioth, device_id, stream_baseline, gateway, request):
    timeout = request.config.getoption("--uplink-timeout")
    deadline = time.monotonic() + timeout
    last_error = None

    while time.monotonic() < deadline:
        if gateway.died():
            pytest.fail(
                f"gateway exited early (code {gateway.proc.returncode}):\n{gateway.log_tail()}"
            )
        try:
            records = golioth.stream_recent(device_id=device_id)
            if _fresh(records, stream_baseline):
                return
            last_error = None
        except GoliothError as e:
            last_error = e  # transient cloud/network blips should not end the run
        time.sleep(POLL_INTERVAL)

    pytest.fail(
        f"no new uplink reached Golioth within {timeout:.0f}s\n"
        + (f"last query error: {last_error}\n" if last_error else "")
        + f"gateway log:\n{gateway.log_tail()}"
    )
