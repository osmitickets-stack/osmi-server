"""Offline refund monitor checks; no AWS, Docker or production connection."""

import importlib.util
from pathlib import Path
import subprocess
import unittest


module = Path(__file__).resolve().parents[1] / "refund_review_metrics.py"
spec = importlib.util.spec_from_file_location("refund_review_metrics", module)
metrics = importlib.util.module_from_spec(spec)
spec.loader.exec_module(metrics)


class RefundReviewMonitorTests(unittest.TestCase):
    def test_open_overdue_and_unassigned_are_aggregate_only(self):
        calls = []

        def read(args):
            calls.append(args)
            return "3|2|1|4"

        self.assertEqual(metrics.collect(read), (3, 2, 1, 4))
        self.assertEqual({item["MetricName"]: item["Value"] for item in
                          metrics.metric_data((3, 2, 1, 4))},
                         {"RefundReviewOpenCases": 3, "RefundReviewOverdueCases": 2,
                          "RefundReviewUnassignedCases": 1, "RefundGuestEmailNeedsAttention": 4})
        self.assertEqual(len(calls), 1)
        self.assertIn("PGOPTIONS=-c statement_timeout=3000", calls[0])
        self.assertNotIn("customer_email", repr(calls))
        self.assertNotIn("qr_code", repr(calls))

    def test_read_failure_cannot_publish_false_zero(self):
        self.assertIsNone(metrics.collect(lambda _: (_ for _ in ()).throw(
            subprocess.TimeoutExpired("docker", 10))))
        for malformed in ("", "0|0", "bad|0|0|0", "1|2|0|0", "-1|0|0|0", "0|0|0|bad"):
            self.assertIsNone(metrics.collect(lambda _, value=malformed: value))


if __name__ == "__main__":
    unittest.main()
