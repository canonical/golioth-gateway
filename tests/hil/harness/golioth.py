"""Synchronous Golioth REST access for the HIL rig, over the async
python-golioth-tools client.
"""

import asyncio
from datetime import datetime, timedelta, timezone

from golioth import Client, Device, DeviceNotFound, Project

DEFAULT_API_URL = "https://api.golioth.io"
LOOKBACK = timedelta(hours=24)


class GoliothError(Exception):
    """A Golioth REST call failed."""


class Golioth:
    def __init__(self, api_key, project_id, *, api_url=DEFAULT_API_URL):
        self._client = Client(api_url=api_url, api_key=api_key)
        self.project_id = project_id
        self.project = None

    def device_id(self, name):
        """Resolve a device name (the cert CN, for a Pouch device) to its Golioth ID."""
        return asyncio.run(self._device_id(name))

    def stream_recent(self, device_id, *, per_page=50):
        """The device's newest stream records (newest first), each as {"time", "deviceId"}."""
        return asyncio.run(self._stream_recent(device_id, per_page))

    async def _get_project(self):
        if self.project is None:
            try:
                self.project = await Project.get_by_id(self._client, self.project_id)
            except Exception as e:
                raise GoliothError(
                    f"cannot open project {self.project_id!r}: {e}"
                ) from e
        return self.project

    async def _device_id(self, name):
        proj = await self._get_project()
        try:
            device = await proj.device_by_name(name)
        except DeviceNotFound as e:
            known = await self._known_names(proj)
            raise GoliothError(
                f"no device named {name!r} in project {self.project_id} (have: {known})"
            ) from e
        except Exception as e:
            raise GoliothError(f"cannot resolve device {name!r}: {e}") from e
        return device.id

    async def _known_names(self, proj):
        try:
            devices = await proj.get_devices()
        except Exception:
            return "unknown"
        return ", ".join(sorted(str(d.name) for d in devices)) or "none"

    async def _stream_recent(self, device_id, per_page):
        proj = await self._get_project()
        now = datetime.now(timezone.utc)
        start = _rfc3339(now - LOOKBACK)
        end = _rfc3339(now + timedelta(hours=1))
        try:
            device = Device(proj, {"id": device_id})
            payload = await device.stream.get(start=start, end=end, per_page=per_page)
        except Exception as e:
            raise GoliothError(f"stream query failed: {e}") from e
        return [_record(r, device_id) for r in _records(payload)]


def _records(payload):
    records = payload.get("list") if isinstance(payload, dict) else None
    if records is None:
        raise GoliothError(f"unexpected response shape: {str(payload)[:200]}")
    return records


def _record(raw, device_id):
    """Normalize an upstream record to the {"time", "deviceId"} the test keys on."""
    return {
        "time": raw.get("time"),
        "deviceId": raw.get("deviceId") or raw.get("device_id") or device_id,
    }


def _rfc3339(ts):
    return ts.astimezone(timezone.utc).isoformat()
