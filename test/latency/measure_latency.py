#!/usr/bin/env python3
"""Compare HTTP round-trip latency for the SAME request sent two ways.

    direct     curl  ->  https://<endpoint><path>
    telemetry  curl  ->  http://localhost:8080/<service><path>
                         -> agent -> EMQX -> HTTP_PROXY connector
                         -> https://<endpoint><path>

The difference between the two medians is the latency overhead the telemetry
bridge adds versus talking to the upstream directly. Because telemetry strictly
adds legs (MQTT round-trip + connector hop), it should always be slower; a
negative overhead means the measurement is not comparing like with like.

FAIR COMPARISON = warm vs warm. A real client (the Landscape snap, snapd) holds
a long-lived connection, so it pays the TLS handshake ONCE and reuses the warm
connection for every subsequent request. To match that, each leg runs a SINGLE
curl process that performs ``samples + 1`` transfers over one reused (keep-alive)
connection; the first (cold) transfer -- which carries the one-time DNS + TCP +
TLS handshake -- is discarded, and the remaining ``samples`` warm transfers are
the measurement. Without this, the direct leg would pay a fresh TLS handshake on
every call while the connector's pooled HTTPS client amortizes it, making
telemetry look artificially faster.

``curl``'s ``%{time_total}`` is the transfer time only and excludes ``snap run``
process startup, so that startup never enters the numbers on either side.
Requests run with sudo because the agent only identifies root-owned callers
(netstat -> /proc -> cgroup).

This is demo tooling for ../../docs/LANDSCAPE_DEMO.md and
../../docs/SNAPD_DEMO.md -- not production code. Stdlib only, no dependencies.
"""

from __future__ import annotations

import argparse
import statistics
import subprocess
import sys
from dataclasses import dataclass


@dataclass
class Stats:
    """Latency statistics for one leg, all values in milliseconds."""

    n: int
    minimum: float
    median: float
    p95: float
    mean: float
    maximum: float
    failures: int


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="measure_latency.py",
        description=(
            "Compare HTTP latency for the same request sent directly to the "
            "upstream versus routed through the telemetry connect-agent. Run "
            "with sudo (the agent only identifies root-owned callers)."
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "examples:\n"
            "  # Snap store metadata lookup\n"
            "  sudo ./measure_latency.py --service snapstore "
            "--endpoint api.snapcraft.io \\\n"
            "    --path '/v2/snaps/find?q=hello-world' \\\n"
            "    --header 'Snap-Device-Series: 16' "
            "--header 'Accept: application/hal+json'\n\n"
            "  # Landscape ping\n"
            "  sudo ./measure_latency.py --service landscape "
            "--endpoint staging.landscape.canonical.com \\\n"
            "    --path '/ping' --method POST --data 'insecure_id=0' "
            "--direct-insecure\n"
        ),
    )
    parser.add_argument(
        "--service",
        required=True,
        help="Agent service segment / local MQTT topic (e.g. snapstore, landscape)",
    )
    parser.add_argument(
        "--endpoint",
        required=True,
        help="Upstream host for the direct comparison (e.g. api.snapcraft.io)",
    )
    parser.add_argument(
        "--path",
        required=True,
        help="Request path incl. any query string (e.g. /v2/snaps/find?q=hello-world)",
    )
    parser.add_argument(
        "--method",
        default=None,
        help="HTTP method (default GET; auto POST when --data is set)",
    )
    parser.add_argument("--data", default=None, help="Request body (string)")
    parser.add_argument(
        "--header",
        action="append",
        default=[],
        dest="headers",
        metavar="'K: V'",
        help="Extra request header (repeatable)",
    )
    parser.add_argument(
        "--samples",
        type=int,
        default=20,
        help="Samples per path (default 20)",
    )
    parser.add_argument(
        "--agent-url",
        default="http://localhost:8080",
        help="Agent base URL (default http://localhost:8080)",
    )
    parser.add_argument(
        "--scheme",
        default="https",
        help="Upstream scheme for the direct path (default https)",
    )
    parser.add_argument(
        "--snap",
        default="http-test.curl",
        help="Confined curl snap app to use (default http-test.curl)",
    )
    parser.add_argument(
        "--direct-insecure",
        action="store_true",
        help=(
            "Skip TLS cert verification on the DIRECT leg only (curl -k). Use "
            "when the confined snap bundles no CA store, so its curl cannot "
            "verify the upstream cert. The telemetry leg is plain http to the "
            "agent, so it is unaffected. Verification cost is sub-millisecond "
            "and does not distort the timing comparison."
        ),
    )

    args = parser.parse_args(argv)

    if not args.path.startswith("/"):
        parser.error("--path must start with '/'")
    if args.samples < 1:
        parser.error("--samples must be a positive integer")
    if args.method is None:
        args.method = "POST" if args.data is not None else "GET"

    return args


def build_curl_args(args: argparse.Namespace) -> list[str]:
    """Build the curl args common to both legs (no URL / no output target).

    The trailing newline in -w lets a single curl invocation emit one
    "<http_code> <time_total_seconds>" line per transfer when several URLs are
    passed (so the connection is reused across them). The per-URL ``-o`` output
    targets are added in ``measure`` -- one per URL is required, otherwise curl
    sends every body after the first to stdout where it corrupts these lines.
    """
    curl = ["-sS", "-X", args.method, "-w", "%{http_code} %{time_total}\n"]
    for header in args.headers:
        curl += ["-H", header]
    if args.data is not None:
        curl += ["--data", args.data]
    return curl


def parse_timing_lines(output: str) -> list[tuple[str, float]]:
    """Parse curl's per-transfer "<http_code> <time_total>" lines.

    Unparseable lines are skipped so a partial/garbled line never aborts a run.
    """
    results: list[tuple[str, float]] = []
    for line in output.splitlines():
        code, _, total = line.strip().partition(" ")
        try:
            results.append((code, float(total)))
        except ValueError:
            continue
    return results


def measure(snap: str, curl_args: list[str], url: str, samples: int) -> tuple[list[float], int]:
    """Measure ``samples`` warm requests against ``url``.

    A SINGLE curl process performs ``samples + 1`` transfers over one reused
    (keep-alive) connection. The first, cold transfer -- which carries the
    one-time DNS + TCP + TLS handshake -- is discarded so the result reflects a
    steady-state, connection-reusing client (as the real Landscape/snapd client
    is). Returns (warm per-request times in seconds, count of non-2xx/3xx warm
    responses).
    """
    urls = [url] * (samples + 1)
    # One -o /dev/null per URL: curl matches output targets to URLs in order.
    # Without one per URL, every body after the first goes to stdout and
    # corrupts the -w timing lines (parsed as failures).
    url_args: list[str] = []
    for u in urls:
        url_args += ["-o", "/dev/null", u]
    cmd = ["sudo", "snap", "run", snap, *curl_args, *url_args]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, check=True)
        output = proc.stdout
    except subprocess.CalledProcessError as exc:
        # curl may abort remaining transfers on a hard error; keep whatever it
        # printed so the caller still sees how far it got.
        output = exc.stdout or ""

    transfers = parse_timing_lines(output)
    warm = transfers[1:]  # drop the cold handshake transfer

    times: list[float] = []
    failures = 0
    for code, seconds in warm:
        if not (code.startswith("2") or code.startswith("3")):
            failures += 1
        times.append(seconds)
        print(".", end="", file=sys.stderr, flush=True)
    print(file=sys.stderr)
    return times, failures


def compute_stats(times_seconds: list[float], failures: int) -> Stats:
    """Summarise per-request seconds into millisecond statistics."""
    ms = sorted(t * 1000 for t in times_seconds)
    n = len(ms)
    if n == 0:
        return Stats(0, 0, 0, 0, 0, 0, failures)

    # Nearest-rank p95 (matches the original awk: ceil(0.95 * n)).
    p95_index = min(n, max(1, -(-95 * n // 100)))
    return Stats(
        n=n,
        minimum=ms[0],
        median=statistics.median(ms),
        p95=ms[p95_index - 1],
        mean=statistics.fmean(ms),
        maximum=ms[-1],
        failures=failures,
    )


def print_report(direct: Stats, telemetry: Stats) -> None:
    header = f"{'path':<10} {'n':>8} {'min':>8} {'median':>8} {'p95':>8} {'mean':>8} {'max':>8}"
    rule = f"{'----':<10} {'----':>8} {'----':>8} {'------':>8} {'----':>8} {'----':>8} {'----':>8}"

    def row(label: str, s: Stats) -> str:
        return (
            f"{label:<10} {s.n:>8} {s.minimum:>8.1f} {s.median:>8.1f} "
            f"{s.p95:>8.1f} {s.mean:>8.1f} {s.maximum:>8.1f}"
        )

    print()
    print(header)
    print(rule)
    print(row("direct", direct))
    print(row("telemetry", telemetry))
    print("(all times in milliseconds)")

    delta = telemetry.median - direct.median
    pct = (delta / direct.median * 100) if direct.median > 0 else 0.0
    print()
    print(f"median latency overhead (telemetry - direct): {delta:.1f} ms ({pct:.0f}%)")
    if delta < 0:
        print(
            "  WARNING: negative overhead is unexpected -- telemetry strictly "
            "adds legs. Likely the two legs are not warm-vs-warm (e.g. the "
            "direct leg is still paying a per-request TLS handshake). Re-check "
            "that connection reuse is working on both sides."
        )

    if direct.failures or telemetry.failures:
        print(file=sys.stderr)
        print(
            f"WARNING: non-2xx/3xx responses -- direct={direct.failures} "
            f"telemetry={telemetry.failures} (of {direct.n or telemetry.n}).",
            file=sys.stderr,
        )
        print(
            "Timings for failed requests are still included; verify the "
            "upstream/connector are healthy.",
            file=sys.stderr,
        )


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)

    direct_url = f"{args.scheme}://{args.endpoint}{args.path}"
    telemetry_url = f"{args.agent_url}/{args.service}{args.path}"

    curl_args = build_curl_args(args)
    direct_args = curl_args + ["-k"] if args.direct_insecure else curl_args

    print(f"method   : {args.method}")
    print(f"direct   : {direct_url}")
    print(f"telemetry: {telemetry_url}")
    print(f"samples  : {args.samples} warm per path (+1 discarded cold/handshake transfer)")
    print()

    print("measuring direct ...", file=sys.stderr)
    direct_times, direct_fail = measure(args.snap, direct_args, direct_url, args.samples)
    direct_stats = compute_stats(direct_times, direct_fail)

    print("measuring telemetry ...", file=sys.stderr)
    telemetry_times, telemetry_fail = measure(args.snap, curl_args, telemetry_url, args.samples)
    telemetry_stats = compute_stats(telemetry_times, telemetry_fail)

    print_report(direct_stats, telemetry_stats)
    return 0


if __name__ == "__main__":
    sys.exit(main())
