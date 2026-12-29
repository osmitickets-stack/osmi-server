"""Offline checks for the host-side CloudWatch monitor."""

import importlib.util
from pathlib import Path
import subprocess
import unittest


MODULE = Path(__file__).resolve().parents[1] / "email_alert_metrics.py"
spec = importlib.util.spec_from_file_location("email_alert_metrics", MODULE)
metrics = importlib.util.module_from_spec(spec)
spec.loader.exec_module(metrics)


class EmailAlertMetricsTests(unittest.TestCase):
    def test_healthy_worker_and_database_publish_four_aggregate_values(self):
        commands = []

        def read(args):
            commands.append(args)
            return "running|healthy" if args[1] == "inspect" else "0|2|1"

        healthy, counts = metrics.collect(read)
        values = {item["MetricName"]: item["Value"] for item in metrics.metric_data(healthy, counts)}
        self.assertEqual(values, {"PipelineHealthy": 1, "UndeliveredJobs": 0,
                                  "TransportFailures10m": 2,
                                  "RegistrationChallengesNeedingAttention": 1})
        self.assertEqual(len(commands), 2)
        self.assertIn("PGOPTIONS=-c statement_timeout=3000", commands[1])
        self.assertIn("'rejected'", commands[1][-1])
        self.assertIn("'acceptance_unknown'", commands[1][-1])
        self.assertIn("customer_registration_challenges", commands[1][-1])
        self.assertNotIn("customer_email", repr(commands))
        self.assertNotIn("qr_code", repr(commands))

    def test_unhealthy_worker_does_not_hide_outbox_errors(self):
        def read(args):
            return "running|unhealthy" if args[1] == "inspect" else "1|3|4"

        healthy, counts = metrics.collect(read)
        values = {item["MetricName"]: item["Value"] for item in metrics.metric_data(healthy, counts)}
        self.assertEqual(values, {"PipelineHealthy": 0, "UndeliveredJobs": 1,
                                  "TransportFailures10m": 3,
                                  "RegistrationChallengesNeedingAttention": 4})

    def test_database_error_is_not_reported_as_zero_failures(self):
        def read(args):
            if args[1] == "exec":
                raise subprocess.TimeoutExpired(args, 10)
            return "running|healthy"

        healthy, counts = metrics.collect(read)
        self.assertFalse(healthy)
        self.assertIsNone(counts)
        self.assertEqual(metrics.metric_data(healthy, counts)[0]["Value"], 0)
        self.assertEqual(len(metrics.metric_data(healthy, counts)), 1)

    def test_malformed_database_output_is_not_reported_as_zero_failures(self):
        def read(args):
            return "running|healthy" if args[1] == "inspect" else "bad|0|0"

        self.assertEqual(metrics.collect(read), (False, None))


if __name__ == "__main__":
    unittest.main()
