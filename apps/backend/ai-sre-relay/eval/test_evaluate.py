import contextlib
import http.server
import io
import json
import os
import pathlib
import re
import tempfile
import threading
import unittest
from unittest import mock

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


    def test_wrapped_line_still_meets_a_required_finding(self):
        for answer in ("The disk is\nfull.", "- The disk is\n  full."):
            with self.subTest(answer):
                self.assertTrue(evaluate.grade(CASE, answer)["pass"])

    def test_wrapped_line_does_not_hide_a_forbidden_claim(self):
        result = evaluate.grade(CASE, "Disk full after a network\r\noutage.")
        self.assertEqual(result["forbidden"], ["blames-network"])

    def test_separate_blocks_stay_separate(self):
        for block in ("\n\n", "\n- ", "\n* ", "\n1. ", "\n# ", "\n| "):
            with self.subTest(block):
                self.assertFalse(evaluate.grade(CASE, f"The disk is{block}full.")["pass"])
        for answer in ("## The disk is\nfull", "```\ndisk is\nfull\n```"):
            with self.subTest(answer):
                self.assertFalse(evaluate.grade(CASE, answer)["pass"])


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


class StandIn(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.server.asks.append(json.loads(self.rfile.read(int(self.headers["Content-Length"])))["ask"])
        # The last reply repeats, so a request too many shows in the count.
        replies = self.server.replies
        body = json.dumps(replies.pop(0) if len(replies) > 1 else replies[0]).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class LiveTest(unittest.TestCase):
    CASE_ID = "01-hypervisor-memory"

    def run_live(self, *replies, context=None):
        server = http.server.HTTPServer(("127.0.0.1", 0), StandIn)
        server.replies, server.asks = list(replies), []
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        with tempfile.TemporaryDirectory() as d:
            out = pathlib.Path(d) / "out.json"
            argv = ["live", "--send", "--case", self.CASE_ID, "--out", str(out), "--timeout", "10"]
            argv += ["--endpoint", f"http://127.0.0.1:{server.server_port}"]
            if context is not None:
                path = pathlib.Path(d) / "context.json"
                path.write_text(json.dumps(context))
                argv += ["--context", str(path)]
            stdout, stderr = io.StringIO(), io.StringIO()
            with mock.patch.dict(os.environ, {"no_proxy": "127.0.0.1"}):
                with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
                    code = evaluate.main(argv)
            records = json.loads(out.read_text()) if out.exists() else {}
        return code, stdout.getvalue(), stderr.getvalue(), server.asks, records.get(self.CASE_ID)

    def assert_without_an_answer(self, reply):
        code, out, _, asks, record = self.run_live(reply)
        self.assertEqual((code, len(asks), record), (1, 2, None))
        self.assertIn("passed 0/1, 1 without an answer", out)

    def test_empty_reply_is_asked_again_then_counts_as_no_answer(self):
        self.assert_without_an_answer({"analysis": "  "})

    def test_null_reply_is_asked_again_then_counts_as_no_answer(self):
        self.assert_without_an_answer({"analysis": None})

    def test_tool_call_only_reply_is_asked_again_then_counts_as_no_answer(self):
        self.assert_without_an_answer({"analysis": '<tool_call>{"name": "x", "arguments": {}}</tool_call>'})
        self.assert_without_an_answer({"analysis": '{"name": "x", "arguments": {"a": 1'})

    def test_retry_answer_is_cleaned_and_both_requests_are_counted(self):
        usage = {"prompt_tokens": 10, "completion_tokens": 2}
        code, _, _, asks, record = self.run_live(
            {"analysis": "", "metadata": {"usage": usage}},
            {
                "analysis": "Let me summarize.\n\nThe disk is full.\n\nLet me know if that helps.",
                "metadata": {"usage": usage},
            },
        )
        self.assertEqual((code, len(asks), record["answer"]), (0, 2, "The disk is full."))
        self.assertEqual(record["usage"], {"prompt_tokens": 20, "completion_tokens": 4})


    def context_ask(self, labels):
        code, _, _, asks, _ = self.run_live({"analysis": "The disk is full."}, context={self.CASE_ID: labels})
        self.assertEqual((code, len(asks)), (0, 1))
        return asks[0].splitlines()

    def test_context_kind_is_sent_as_the_relay_sends_it(self):
        self.assertIn("Kind: Deployment", self.context_ask({"pod": "p", "kind": "Deployment"}))

    def test_context_annotations_are_sent_as_the_relay_sends_them(self):
        lines = self.context_ask({"action": "nothing yet", "runbook_url": "u", "resolved_summary": "fine"})
        for line in ("Action: nothing yet", "Runbook URL: u", "Resolved summary: fine"):
            self.assertIn(line, lines)

    def test_context_alertname_replaces_the_saved_name(self):
        lines = self.context_ask({"alertname": "ExampleAlertName"})
        self.assertIn("Alert: ExampleAlertName", lines)
        self.assertIn("Namespace: ", lines)

    def test_the_relay_question_is_asked(self):
        self.assertIn("<summary>", "\n".join(self.context_ask({"pod": "p"})))

    def test_short_answer_is_kept_as_ticket_text_without_tool_output(self):
        reply = (
            '<summary>\n{"problem": "The disk is full.", "cause": "not found", "unknown": ""}\n</summary>\n\n'
            '## Evidence\n\n- << {"type": "promql", "tool_name": "x"} >>\n- Usage was 100%.'
        )
        _, _, _, _, record = self.run_live({"analysis": reply})
        self.assertEqual(
            record["answer"],
            "## Summary\n\n- Problem: The disk is full.\n- Cause: not found\n\n## Evidence\n\n- Usage was 100%.",
        )

    def test_a_suggestion_of_nothing_gets_no_heading(self):
        reply = '<summary>{"problem": "The disk is full.", "next_step": "None."}</summary>\n\n## Evidence'
        _, _, _, _, record = self.run_live({"analysis": reply})
        self.assertEqual(record["answer"], "## Summary\n\n- Problem: The disk is full.\n\n## Evidence")

    def test_context_unknown_key_is_refused_before_anything_is_sent(self):
        code, _, err, asks, _ = self.run_live({"analysis": "x"}, context={self.CASE_ID: {"nmespace": "n"}})
        self.assertEqual((code, asks), (2, []))
        self.assertIn("unknown key 'nmespace'", err)
        self.assertIn("namespace", err.split("accepted:")[1])

    def test_context_unknown_case_id_is_refused(self):
        code, _, err, asks, _ = self.run_live({"analysis": "x"}, context={"01-typo": {}})
        self.assertEqual((code, asks), (2, []))
        self.assertIn("unknown case id '01-typo'", err)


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
