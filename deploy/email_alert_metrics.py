"""Publish minimal, non-personal transactional email health metrics from EC2.

Run once per minute with systemd. The CloudWatch alarm treats a missing
PipelineHealthy datapoint as a failure, so a stopped timer is observable too.
"""

from __future__ import annotations

import subprocess
import sys
from typing import Callable


NAMESPACE = "OSMI/TransactionalEmail"
DIMENSIONS = [{"Name": "Service", "Value": "email-worker"}]
COUNTS_SQL = (
    "SELECT "
    "(SELECT count(*) FROM notifications.ticket_email_jobs "
    "WHERE status IN ('exhausted','rejected','acceptance_unknown')) , "
    "(SELECT count(*) FROM notifications.ticket_email_attempts "
    "WHERE status='transport_failed' AND created_at >= now()-interval '10 minutes') , "
    "(SELECT count(*) FROM auth.customer_registration_challenges c "
    "LEFT JOIN auth.customer_registration_send_attempts a ON a.id=c.attempt_id "
    "WHERE c.delivery_status='acceptance_unknown' "
    "OR (c.expires_at>now() AND ((c.delivery_status IN ('pending','preparing') "
    "AND c.updated_at<now()-interval '2 minutes') "
    "OR a.status IN ('bounced','complained','rejected'))))"
)


def run_command(args: list[str]) -> str:
    result = subprocess.run(
        args, capture_output=True, text=True, encoding="utf-8", timeout=10,
        check=False,
    )
    if result.returncode:
        raise RuntimeError("local monitoring read failed")
    return result.stdout.strip()


def collect(run: Callable[[list[str]], str] = run_command) -> tuple[bool, tuple[int, int, int] | None]:
    worker_ok = False
    try:
        worker_ok = run([
            "docker", "inspect", "--format",
            "{{.State.Status}}|{{.State.Health.Status}}", "osmi-email-worker",
        ]) == "running|healthy"
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        pass

    counts = None
    try:
        raw = run([
            "docker", "exec", "-e", "PGOPTIONS=-c statement_timeout=3000",
            "osmi-postgres", "psql", "-X", "-w", "-U", "osmi",
            "-d", "osmidb", "-At", "-F", "|", "-c", COUNTS_SQL,
        ])
        parts = raw.split("|")
        if len(parts) == 3 and all(part.isascii() and part.isdecimal() for part in parts):
            counts = (int(parts[0]), int(parts[1]), int(parts[2]))
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        pass
    return worker_ok and counts is not None, counts


def metric_data(healthy: bool, counts: tuple[int, int, int] | None) -> list[dict]:
    data = [{
        "MetricName": "PipelineHealthy", "Dimensions": DIMENSIONS,
        "Value": 1 if healthy else 0, "Unit": "Count",
    }]
    if counts is not None:
        undelivered, transport_failures, registration_attention = counts
        data.extend([
            {"MetricName": "UndeliveredJobs", "Dimensions": DIMENSIONS,
             "Value": undelivered, "Unit": "Count"},
            {"MetricName": "TransportFailures10m", "Dimensions": DIMENSIONS,
             "Value": transport_failures, "Unit": "Count"},
            {"MetricName": "RegistrationChallengesNeedingAttention", "Dimensions": DIMENSIONS,
             "Value": registration_attention, "Unit": "Count"},
        ])
    return data


def main() -> int:
    healthy, counts = collect()
    if len(sys.argv) == 2 and sys.argv[1] == "--dry-run":
        print("EMAIL_MONITOR_DRY_RUN_PASS" if healthy else "EMAIL_MONITOR_DRY_RUN_DEGRADED")
        return 0 if healthy else 1
    if len(sys.argv) != 1:
        print("EMAIL_MONITOR_ARGUMENT_ERROR")
        return 2
    try:
        import boto3
        from botocore.config import Config

        client = boto3.client(
            "cloudwatch", region_name="us-east-1",
            config=Config(retries={"total_max_attempts": 1}, connect_timeout=3, read_timeout=5),
        )
        client.put_metric_data(Namespace=NAMESPACE, MetricData=metric_data(healthy, counts))
    except Exception:
        print("EMAIL_MONITOR_PUBLISH_FAIL")
        return 1
    print("EMAIL_MONITOR_PASS" if healthy else "EMAIL_MONITOR_DEGRADED")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
