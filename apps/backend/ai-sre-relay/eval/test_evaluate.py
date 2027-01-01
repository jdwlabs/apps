import contextlib
import io
import json
import os
import pathlib
import re
import tempfile
import unittest

import evaluate

CASE = {
    "must": [{"id": "cause", "any": [r"disk (is )?full", r"no space left"]}],
    "must_not": [{"id": "blames-network", "any": [r"network outage"]}],
}


class GradeTest(unittest.TestCase):
    def test_right_answer_passes(self):
        self.assertTrue(evaluate.grade(CASE, "The **disk** is full.")["pass"])

    def test_wrong_answer_fails(self):
        result = evaluate.grade(CASE, "The pod was restarted by the scheduler.")
        self.assertEqual((result["pass"], result["missing"]), (False, ["cause"]))

    def test_forbidden_claim_fails_even_with_the_right_finding(self):
        result = evaluate.grade(CASE, "Disk full, caused by a Network outage.")
        self.assertEqual((result["pass"], result["forbidden"]), (False, ["blames-network"]))


class ReplayTest(unittest.TestCase):
    def run_main(self, *argv):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            return evaluate.main(list(argv))

    def test_committed_results_match(self):
        self.assertEqual(self.run_main("replay"), 0)

    def test_changed_grading_exits_non_zero(self):
        committed = json.loads((evaluate.HERE / "results.json").read_text())
        first = next(iter(committed["results"].values()))
        first["pass"] = not first["pass"]
        with tempfile.TemporaryDirectory() as d:
            path = pathlib.Path(d) / "results.json"
            path.write_text(json.dumps(committed))
            self.assertEqual(self.run_main("replay", "--expected", str(path)), 1)

    def test_live_refuses_without_confirmation(self):
        self.assertEqual(self.run_main("live", "--endpoint", "http://unused.invalid"), 2)


class CaseFileTest(unittest.TestCase):
    def test_at_least_ten_cases_with_rules_and_truth(self):
        cases = evaluate.load_cases()
        self.assertGreaterEqual(len(cases), 10)
        for case in cases:
            self.assertTrue(case["must"], case["id"])
            self.assertTrue(case["source_of_truth"], case["id"])


class CostTest(unittest.TestCase):
    PRICE = {"input_per_million": 1.0, "output_per_million": 2.0}

    def test_recorded_tokens_times_list_price(self):
        usage = {"prompt_tokens": 1_000_000, "completion_tokens": 500_000}
        self.assertAlmostEqual(evaluate.list_price_cost(usage, self.PRICE), 2.0)

    def test_missing_tokens_or_price_stay_unknown(self):
        self.assertIsNone(evaluate.list_price_cost(None, self.PRICE))
        self.assertIsNone(evaluate.list_price_cost({"prompt_tokens": 1}, self.PRICE))
        free = {"input_per_million": None, "output_per_million": None}
        self.assertIsNone(evaluate.list_price_cost({"prompt_tokens": 1, "completion_tokens": 1}, free))


# Case files are published, so anything that identifies the live estate is refused.
PRIVATE = {
    "ipv4 address": r"\b(?:\d{1,3}\.){3}\d{1,3}\b",
    "ipv6 address": r"\b(?:[0-9a-f]{1,4}:){4,}[0-9a-f]{0,4}\b|\b[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*::|\[::\]",
    "email": r"[\w.+-]+@[\w-]+\.\w+",
    "url": r"\b[a-z]+://",
    "dns name": r"\.(svc|local|lan|internal)\b|\b[\w-]+\.(com|net|org|io|dev|tech)\b",
    "home directory": r"/(home|Users)/\w+",
    "organisation or tenant name": r"jdw",
    "node or host name": r"\btalos-[a-z0-9]{3}-[a-z0-9]{3}\b|\bpve\d*\b|\b(worker|node|host|server)-\d+\b",
    "ticket key": r"\b(OPS|JDW|JDWLABS)-\d+",
    "pod or replicaset suffix": r"\b[a-z]+(-[a-z]+)*-(?=[a-z0-9]*\d)[a-z0-9]{8,10}(-[a-z0-9]{5})?\b",
    "alert fingerprint or hash": r"\b[0-9a-f]{12,}\b",
    "secret-like token": r"\b(gh[pousr]_|sk-|xox[bap]-|AKIA)[\w-]{8,}|-----BEGIN|\b[A-Za-z0-9+/_]{32,}={0,2}\b",
    "credential assignment": r"(password|passwd|token|api[_-]?key|secret)\s*[:=]\s*[^\s<]{6,}",
}


def private_matches(text, extra=""):
    patterns = dict(PRIVATE)
    if extra:
        patterns["locally denied name"] = extra
    return [name for name, p in patterns.items() if re.search(p, text, re.IGNORECASE)]


class PrivacyTest(unittest.TestCase):
    def test_case_files_carry_no_private_detail(self):
        # Names that are themselves private cannot be listed here; a local list covers them.
        extra = os.environ.get("EVAL_EXTRA_DENY", "")
        files = [*sorted((evaluate.HERE / "cases").iterdir()), evaluate.HERE / "results.json"]
        self.assertTrue(files)
        for path in files:
            with self.subTest(path.name):
                self.assertEqual(private_matches(path.read_text(encoding="utf-8"), extra), [])

    def test_scanner_catches_each_kind(self):
        # Assembled at run time so that secret scanners do not flag this file.
        samples = {
            "ipv4 address": ".".join(["10", "0", "0", "1"]),
            "ipv6 address": "fd00" + "::1",
            "email": "someone@" + "example.org",
            "url": "https" + "://x",
            "dns name": "example" + ".com",
            "home directory": "/home/" + "someone",
            "organisation or tenant name": "jdw" + "-thing",
            "node or host name": "worker-" + "01",
            "ticket key": "OPS-" + "1",
            "pod or replicaset suffix": "web-" + "5b6dd8d57d-lkf4f",
            "alert fingerprint or hash": "0f" * 6,
            "secret-like token": "ghp_" + "a" * 36,
            "credential assignment": "password=" + "hunter2hunter2",
        }
        self.assertEqual(samples.keys(), PRIVATE.keys())
        for name, sample in samples.items():
            with self.subTest(name):
                self.assertIn(name, private_matches(sample))

    def test_scanner_catches_other_spellings(self):
        for name, sample in (
            ("dns name", "svc.cluster." + "local"),
            ("dns name", "host.example" + ".com"),
            ("node or host name", "talos-" + "abc-123"),
        ):
            with self.subTest(sample):
                self.assertIn(name, private_matches(sample))


if __name__ == "__main__":
    unittest.main()
