"""Publish aggregate refund review counts without customer or ticket data.

Installed only with the separately authorized refund release. Missing data is
breaching in the companion CloudWatch alarm so a stopped timer is observable.
"""

from __future__ import annotations

import subprocess
import sys
from typing import Callable


NAMESPACE = "OSMI/TransactionalEmail"  # existing restricted PutMetricData policy
DIMENSIONS = [{"Name": "Service", "Value": "refund-review"}]
COUNTS_SQL = """
SELECT open_cases, overdue_cases, unassigned_cases,
       (SELECT count(*) FROM billing.refund_guest_access
        WHERE (challenge_delivery_status='sending' AND challenge_send_lease_until<=now())
           OR (updated_at>now()-interval '1 hour' AND challenge_expires_at IS NOT NULL
               AND (challenge_delivery_status IN ('acceptance_unknown','bounced','complained','rejected')
                    OR (challenge_delivery_status='pending' AND updated_at<now()-interval '2 minutes'))))
FROM billing.refund_review_alert_counts
"""


def run_command(args: list[str]) -> str:
    result = subprocess.run(args, capture_output=True, text=True, encoding="utf-8",
                            timeout=10, check=False)
    if result.returncode:
        raise RuntimeError("refund review count read failed")
    return result.stdout.strip()


def collect(run: Callable[[list[str]], str] = run_command) -> tuple[int, int, int, int] | None:
    try:
        raw = run(["docker", "exec", "-e", "PGOPTIONS=-c statement_timeout=3000",
                   "osmi-postgres", "psql", "-X", "-w", "-U", "osmi", "-d", "osmidb",
                   "-At", "-F", "|", "-c", COUNTS_SQL])
        parts = raw.split("|")
        if len(parts) != 4 or not all(part.isascii() and part.isdecimal() for part in parts):
            return None
        values = tuple(int(part) for part in parts)
        if values[1] > values[0] or values[2] > values[0]:
            return None
        return values
    except (OSError, RuntimeError, subprocess.TimeoutExpired):
        return None


def metric_data(counts: tuple[int, int, int, int]) -> list[dict]:
    return [{"MetricName": name, "Dimensions": DIMENSIONS, "Value": value, "Unit": "Count"}
            for name, value in zip(("RefundReviewOpenCases", "RefundReviewOverdueCases",
                                    "RefundReviewUnassignedCases",
                                    "RefundGuestEmailNeedsAttention"), counts)]


def main() -> int:
    counts = collect()
    if len(sys.argv) == 2 and sys.argv[1] == "--dry-run":
        print("REFUND_REVIEW_MONITOR_DRY_RUN_PASS" if counts is not None else "REFUND_REVIEW_MONITOR_DRY_RUN_FAIL")
        return 0 if counts is not None else 1
    if len(sys.argv) != 1:
        print("REFUND_REVIEW_MONITOR_ARGUMENT_ERROR")
        return 2
    if counts is None:
        print("REFUND_REVIEW_MONITOR_READ_FAIL")
        return 1  # Never publish zero after a failed DB read.
    try:
        import boto3
        from botocore.config import Config

        client = boto3.client("cloudwatch", region_name="us-east-1",
                              config=Config(retries={"total_max_attempts": 1},
                                            connect_timeout=3, read_timeout=5))
        client.put_metric_data(Namespace=NAMESPACE, MetricData=metric_data(counts))
    except Exception:
        print("REFUND_REVIEW_MONITOR_PUBLISH_FAIL")
        return 1
    print("REFUND_REVIEW_MONITOR_PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
