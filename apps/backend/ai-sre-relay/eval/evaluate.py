#!/usr/bin/env python3
"""Grade recorded (replay) or fresh (live) alert investigations with plain rule checks."""

import argparse
import http.client
import json
import pathlib
import re
import sys
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
UNKNOWN = "unknown"

# The cleaning below mirrors the relay's sanitizeAnalysis; change both together.
INVESTIGATE_ATTEMPTS = 2
# The labels and the annotation that the relay puts in its prompt.
CONTEXT_KEYS = ("alertname", "severity", "namespace", "pod", "kind", "description")
TOOL_CALL_MARKUP = re.compile(
    r"<tool_call>.*?(?:</tool_call>|\Z)|<function=.*?(?:</function>|\Z)|<parameter=.*?(?:</parameter>|\Z)", re.DOTALL
)
ORPHAN_TOOL_CALL_MARKUP = re.compile(r"</?(?:tool_call|function|parameter)(?:=[^>]*)?>")
LEADING_FILLER = re.compile(
    r"\b(let me|i['’]ll|i will|i['’]ve|i have|i['’]m|i am|now i|first,? i|to summarize|here['’]s (a |the |my )?(summary|what i))\b",
    re.IGNORECASE | re.ASCII,
)
TRAILING_FILLER = re.compile(
    r"\b(let me know|feel free to|hope (this|that) helps|happy to (help|dig)|if you( would|['’]d)? like)\b",
    re.IGNORECASE | re.ASCII,
)


def load_cases(directory=HERE / "cases"):
    cases = []
    for path in sorted(pathlib.Path(directory).glob("*.json")):
        case = json.loads(path.read_text(encoding="utf-8"))
        case["id"] = path.stem
        case["answer"] = path.with_suffix(".md").read_text(encoding="utf-8")
        cases.append(case)
    return cases


# A line that starts its own block is never joined to the one above it.
BLOCK_START = re.compile(r"\s*([-+*]\s|\d+[.)]\s|#{1,6}\s|[|>]|```|~~~|(-{3,}|={3,})\s*$)")
# Nothing is joined below these; list items are absent so that their wrapped lines join them.
ONE_LINE_BLOCK = re.compile(r"\s*(#{1,6}\s|[|>]|(-{3,}|={3,})\s*$)")


def join_wrapped(text):
    lines, fenced, open_paragraph = [], False, False
    for line in text.splitlines():
        fence = line.lstrip().startswith(("```", "~~~"))
        if open_paragraph and line.strip() and not BLOCK_START.match(line):
            lines[-1] = f"{lines[-1].rstrip()} {line.lstrip()}"
        else:
            lines.append(line)
        fenced ^= fence
        open_paragraph = bool(line.strip()) and not (fenced or fence or ONE_LINE_BLOCK.match(line))
    return "\n".join(lines)


def normalise(text):
    # Markdown emphasis and line wrapping must not decide whether a phrase matches.
    text = re.sub(r"[*`]", "", join_wrapped(text))
    return re.sub(r"[ \t]+", " ", text)


def _matches(rule, text):
    return any(re.search(p, text, re.IGNORECASE) for p in rule["any"])


def grade(case, answer):
    text = normalise(answer)
    missing = [r["id"] for r in case["must"] if not _matches(r, text)]
    forbidden = [r["id"] for r in case["must_not"] if _matches(r, text)]
    return {"pass": not missing and not forbidden, "missing": missing, "forbidden": forbidden}


def _is_json_tool_call(text):
    # A block cut off mid-object does not parse, so the shape decides.
    if not text.startswith(("{", "[")):
        return False
    if any(key in text for key in ('"tool_calls"', '"tool_call"', '"invocation"')):
        return True
    return any(key in text for key in ('"name"', '"tool"')) and any(
        key in text for key in ('"arguments"', '"parameters"', '"params"')
    )


def _is_filler(paragraph, marker):
    paragraph = paragraph.strip()
    if not paragraph:
        return True
    # The relay's limit counts bytes.
    if len(paragraph.encode("utf-8", "surrogatepass")) > 300 or paragraph[0] in "#-*|`>0123456789":
        return False
    return bool(marker.search(paragraph))


def clean_analysis(raw):
    """What the relay would publish from one reply; empty when it would ask again."""
    text = TOOL_CALL_MARKUP.sub("", raw.strip()).strip()
    text = ORPHAN_TOOL_CALL_MARKUP.sub("", text).strip()
    if _is_json_tool_call(text):
        return ""
    paragraphs = re.split(r"\r?\n[ \t]*\r?\n", text)
    while paragraphs and _is_filler(paragraphs[0], LEADING_FILLER):
        paragraphs.pop(0)
    while paragraphs and _is_filler(paragraphs[-1], TRAILING_FILLER):
        paragraphs.pop()
    return "\n\n".join(paragraphs).strip()


def run_replay(cases):
    results = {c["id"]: grade(c, c["answer"]) for c in cases}
    passed = sum(r["pass"] for r in results.values())
    return {"cases": len(results), "passed": passed, "results": results}


def replay(args):
    report = run_replay(load_cases())
    expected_path = pathlib.Path(args.expected)
    for case_id, r in report["results"].items():
        detail = "".join(
            f" {key}={','.join(r[key])}" for key in ("missing", "forbidden") if r[key]
        )
        print(f"{'PASS' if r['pass'] else 'FAIL'} {case_id}{detail}")
    print(f"passed {report['passed']}/{report['cases']}")
    if args.update:
        expected_path.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
        print(f"wrote {expected_path.name}; format it with Prettier before committing")
        return 0
    if not expected_path.exists():
        print(f"error: no committed result file {expected_path}", file=sys.stderr)
        return 2
    if json.loads(expected_path.read_text(encoding="utf-8")) != report:
        print("error: grading differs from the committed results (review, then --update)", file=sys.stderr)
        return 1
    return 0


def list_price_cost(usage, price):
    """Dollars for one investigation, or None when either side was not recorded."""
    if not usage or not price or price.get("input_per_million") is None:
        return None
    if "prompt_tokens" not in usage or "completion_tokens" not in usage:
        return None
    return (
        usage["prompt_tokens"] * price["input_per_million"]
        + usage["completion_tokens"] * price["output_per_million"]
    ) / 1_000_000


def build_ask(alert):
    """Follows the relay's prompt, without the fingerprint that only a real alert has."""
    lines = ["Investigate this firing Prometheus alert and identify the root cause."]
    for key in CONTEXT_KEYS:
        # The relay writes the first three lines even when they are empty.
        if key in CONTEXT_KEYS[:3] or alert.get(key):
            label = "Alert" if key == "alertname" else key.capitalize()
            lines.append(f"{label}: {alert.get(key, '')}")
    return "\n".join(lines) + "\n"


def load_context(path, case_ids):
    """Real alert labels per case id. Anything that would be silently ignored is refused."""
    context = json.loads(pathlib.Path(path).read_text(encoding="utf-8"))
    if not isinstance(context, dict):
        raise ValueError("expected an object keyed by case id")
    for case_id, labels in context.items():
        if case_id not in case_ids:
            raise ValueError(f"unknown case id {case_id!r}")
        if not isinstance(labels, dict):
            raise ValueError(f"{case_id}: expected an object of labels")
        unknown = sorted(set(labels) - set(CONTEXT_KEYS))
        if unknown:
            raise ValueError(
                f"{case_id}: unknown key {', '.join(map(repr, unknown))} (accepted: {', '.join(CONTEXT_KEYS)})"
            )
    return context


def expected_cost_line(price, cases):
    if not price or price.get("input_per_million") is None:
        return f"expected cost: {UNKNOWN} (no list price given)"
    return (
        f"expected cost: {UNKNOWN} (no token counts were recorded for these {cases} cases; "
        f"list price per million tokens: in ${price['input_per_million']}, out ${price['output_per_million']})"
    )


def post_chat(endpoint, model, ask, timeout):
    body = json.dumps({"ask": ask, "model": model, "stream": False}).encode()
    request = urllib.request.Request(
        endpoint.rstrip("/") + "/api/chat", data=body, headers={"Content-Type": "application/json"}
    )
    with urllib.request.urlopen(request, timeout=timeout) as response:
        reply = json.load(response)
    # The relay reads null as empty and rejects any other type without asking again.
    reply = {} if reply is None else reply
    if not isinstance(reply, dict) or not isinstance(reply.get("analysis") or "", str):
        raise ValueError("unexpected reply shape")
    return reply


def total_usage(usages):
    """Tokens of every request of one investigation, or None when one did not report them."""
    if len(usages) == 1:
        return usages[0]
    keys = ("prompt_tokens", "completion_tokens")
    if not all(usage and all(key in usage for key in keys) for usage in usages):
        return None
    return {key: sum(usage[key] for usage in usages) for key in keys}


def investigate(args, ask):
    """The cleaned answer (empty if every attempt was unusable) and the tokens spent."""
    usages = []
    for _ in range(INVESTIGATE_ATTEMPTS):
        reply = post_chat(args.endpoint, args.model, ask, args.timeout)
        usages.append((reply.get("metadata") or {}).get("usage"))
        answer = clean_analysis(reply.get("analysis") or "")
        if answer:
            break
    return answer, total_usage(usages)


def live(args):
    if not args.send:
        print("error: live mode sends requests to a model; pass --send to confirm", file=sys.stderr)
        return 2
    every_case = load_cases()
    cases = [c for c in every_case if not args.case or c["id"] in args.case]
    if not cases:
        print("error: no cases selected", file=sys.stderr)
        return 2
    context = {}
    if args.context:
        try:
            context = load_context(args.context, {c["id"] for c in every_case})
        except (OSError, ValueError) as error:
            print(f"error: --context: {error}", file=sys.stderr)
            return 2
    price = None
    if args.price_in is not None and args.price_out is not None:
        price = {"input_per_million": args.price_in, "output_per_million": args.price_out}
    print(f"cases: {len(cases)}  endpoint model: {args.model}")
    print(expected_cost_line(price, len(cases)))
    passed = failed = 0
    records = {}
    for case in cases:
        alert = {"alertname": case["alert"], "severity": case["severity"], **context.get(case["id"], {})}
        try:
            answer, usage = investigate(args, build_ask(alert))
        except (OSError, ValueError, http.client.HTTPException) as error:
            failed += 1
            print(f"ERROR {case['id']} {type(error).__name__}")
            continue
        if not answer:
            failed += 1
            print(f"ERROR {case['id']} no usable answer after {INVESTIGATE_ATTEMPTS} attempts")
            continue
        result = grade(case, answer)
        cost = list_price_cost(usage, price)
        passed += result["pass"]
        records[case["id"]] = {**result, "usage": usage, "cost_at_list_price": cost, "answer": answer}
        print(
            f"{'PASS' if result['pass'] else 'FAIL'} {case['id']} "
            f"tokens={usage.get('prompt_tokens', UNKNOWN) if usage else UNKNOWN}/"
            f"{usage.get('completion_tokens', UNKNOWN) if usage else UNKNOWN} "
            f"tokens-at-list-price={UNKNOWN if cost is None else f'${cost:.4f}'}"
        )
        if args.out:
            pathlib.Path(args.out).write_text(json.dumps(records, indent=2) + "\n", encoding="utf-8")
    print(f"passed {passed}/{len(cases)}" + (f", {failed} without an answer" if failed else ""))
    return 1 if failed else 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_subparsers(dest="mode", required=True)
    p = modes.add_parser("replay", help="grade the saved answers; free")
    p.add_argument("--expected", default=str(HERE / "results.json"))
    p.add_argument("--update", action="store_true", help="rewrite the committed results")
    p.set_defaults(run=replay)
    p = modes.add_parser("live", help="ask a running investigator; started by hand only")
    p.add_argument("--endpoint", required=True, help="base URL of the investigator")
    p.add_argument("--send", action="store_true", help="confirm that requests may be sent")
    p.add_argument("--model", default="sre-investigator")
    p.add_argument("--price-in", type=float, help="list price of the answering backend, dollars per million input tokens")
    p.add_argument("--price-out", type=float, help="the same for output tokens")
    p.add_argument("--case", action="append", help="limit to this case id (repeatable)")
    p.add_argument("--context", help="uncommitted JSON of real alert labels per case id")
    p.add_argument("--out", help="write answers and grades here (may hold private detail)")
    p.add_argument("--timeout", type=int, default=600)
    p.set_defaults(run=live)
    args = parser.parse_args(argv)
    return args.run(args)


if __name__ == "__main__":
    sys.exit(main())
