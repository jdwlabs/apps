#!/bin/bash
# Runs the attribution check from the workflow against a fake gh. A long
# message used to make grep -q close the pipe while the decoder was still
# writing; under pipefail that counted as a missing trailer, or let an agent
# author slip through the web-flow exemption.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WF="${ROOT}/.github/workflows/agent-identity.yml"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
mkdir "$TMP/bin"

python3 - "$WF" "$TMP/check.sh" <<'PY'
import pathlib, sys
src, dst = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
lines = src.read_text().splitlines()
start = None
for i, line in enumerate(lines):
    if line == "        run: |":
        start = i + 1
        break
if start is None:
    raise SystemExit("workflow has no run block")
body = []
for line in lines[start:]:
    if line and not line.startswith("          "):
        break
    body.append(line[10:] if line.startswith("          ") else line)
dst.write_text("\n".join(body) + "\n")
PY

cat >"$TMP/bin/gh" <<'STUB'
#!/usr/bin/env bash
# Serves the commit count or the encoded commit list the check asks for.
if [[ "$*" == *"/commits"* ]]; then
  cat "${FAKE_GH_COMMITS}"
else
  cat "${FAKE_GH_COUNT}"
fi
STUB
chmod +x "$TMP/bin/gh"

PASS=0
FAIL=0
ok() { PASS=$((PASS + 1)); printf 'ok   %s\n' "$1"; }
no() { FAIL=$((FAIL + 1)); printf 'FAIL %s\n     %s\n' "$1" "$2"; }

b64() { printf '%s' "$1" | base64 -w0; }

# One encoded line in the same colon-separated shape the workflow reads.
write_commit() {
  local sha="$1" verified="$2" msg="$3" clogin="$4" alogin="$5"
  local aname="$6" aemail="$7" cname="$8" cemail="$9"
  printf '%s:%s:%s:%s:%s:%s:%s:%s:%s\n' \
    "$sha" "$verified" "$(b64 "$msg")" "$(b64 "$clogin")" "$(b64 "$alogin")" \
    "$(b64 "$aname")" "$(b64 "$aemail")" "$(b64 "$cname")" "$(b64 "$cemail")" \
    >"$TMP/commits"
  printf '1\n' >"$TMP/count"
}

run_check() {
  local author="$1"
  PATH="$TMP/bin:$PATH" \
    GH_TOKEN=fake \
    PR_REPO=example/repo \
    PR_NUMBER=1 \
    PR_AUTHOR="$author" \
    AGENT_IDENTITY=jdwlabs-agent-bot \
    FAKE_GH_COMMITS="$TMP/commits" \
    FAKE_GH_COUNT="$TMP/count" \
    bash "$TMP/check.sh" >"$TMP/out" 2>"$TMP/err"
}

expect_pass() {
  local label="$1" author="$2"
  if run_check "$author"; then ok "$label"; else no "$label" "$(tr '\n' ' ' <"$TMP/err") $(tr '\n' ' ' <"$TMP/out")"; fi
}

expect_fail() {
  local label="$1" author="$2"
  if run_check "$author"; then no "$label" "check passed"; else ok "$label"; fi
}

SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
AGENT=jdwlabs-agent-bot
HUMAN=human-dev
PAD=$(python3 -c 'print("x" * 200000)')
TRAILERS=$'Co-Authored-By: Example Agent <agent@example.invalid>\nAssisted-by: Example:model-id'
GOOD_LONG=$(printf '%s\n%s\n' "$TRAILERS" "$PAD")
BAD_LONG=$(printf 'unattributed change\n%s\n' "$PAD")
GOOD_END=$(printf '%s\n%s\n' "$PAD" "$TRAILERS")
# First line matches the agent pattern; the rest makes the old pipeline race.
LONG_AGENT=$(printf '%s\n%s\n' "$AGENT" "$PAD")

echo "== long attributed agent commit is accepted =="
write_commit "$SHA" false "$GOOD_LONG" "$AGENT" "$AGENT" "$AGENT" \
  "${AGENT}@users.noreply.github.com" "$AGENT" "${AGENT}@users.noreply.github.com"
expect_pass "long attributed agent commit" "$AGENT"

echo "== long unattributed agent commit is refused =="
write_commit "$SHA" false "$BAD_LONG" "$AGENT" "$AGENT" "$AGENT" \
  "${AGENT}@users.noreply.github.com" "$AGENT" "${AGENT}@users.noreply.github.com"
expect_fail "long unattributed agent commit" "$AGENT"

echo "== trailers at the end of a long message still count =="
write_commit "$SHA" false "$GOOD_END" "$AGENT" "$AGENT" "$AGENT" \
  "${AGENT}@users.noreply.github.com" "$AGENT" "${AGENT}@users.noreply.github.com"
expect_pass "trailers at end of long message" "$AGENT"

echo "== human commit without trailers is accepted =="
write_commit "$SHA" false "human change" "$HUMAN" "$HUMAN" "Human Dev" \
  "human@example.invalid" "Human Dev" "human@example.invalid"
expect_pass "human commit without trailers" "$HUMAN"

echo "== signed web-flow human commit is exempt =="
write_commit "$SHA" true "Update from the web UI" "web-flow" "$HUMAN" "Human Dev" \
  "human@example.invalid" "GitHub" "noreply@github.com"
expect_pass "signed web-flow human commit" "$HUMAN"

echo "== signed web-flow agent commit without trailers is refused =="
write_commit "$SHA" true "$BAD_LONG" "web-flow" "$AGENT" "$AGENT" \
  "${AGENT}@users.noreply.github.com" "GitHub" "noreply@github.com"
expect_fail "signed web-flow agent commit without trailers" "$HUMAN"

echo "== long author field that names the agent is not exempted =="
write_commit "$SHA" true "$BAD_LONG" "web-flow" "$HUMAN" "$LONG_AGENT" \
  "human@example.invalid" "GitHub" "noreply@github.com"
expect_fail "long author name matching the agent" "$HUMAN"

expect_undecodable() {
  local label="$1" text="$2"
  if run_check "$HUMAN"; then no "$label" "check passed"
  elif grep -q "$text" "$TMP/out" "$TMP/err"; then ok "$label"
  else no "$label" "refused for another reason: $(tr '\n' ' ' <"$TMP/out")"; fi
}

# Only human identities here: an agent's commit would be refused anyway, and
# the guard would go untested.
echo "== a message that cannot be decoded stops the check =="
h=$(b64 "$HUMAN")
printf '%s:false:%%:%s:%s:%s:%s:%s:%s\n' "$SHA" "$h" "$h" "$h" "$h" "$h" "$h" >"$TMP/commits"
printf '1\n' >"$TMP/count"
expect_undecodable "undecodable commit message" "Cannot decode the message"

echo "== an author that cannot be decoded gets no web-flow exemption =="
printf '%s:true:%s:%s:%%:%s:%s:%s:%s\n' "$SHA" "$h" "$(b64 web-flow)" "$h" "$h" "$h" "$h" >"$TMP/commits"
expect_undecodable "undecodable author on a web-flow commit" "Cannot decode an author field"

echo "== 50 long good and bad commits =="
good_miss=0
bad_pass=0
for _ in $(seq 1 50); do
  write_commit "$SHA" false "$GOOD_LONG" "$AGENT" "$AGENT" "$AGENT" \
    "${AGENT}@users.noreply.github.com" "$AGENT" "${AGENT}@users.noreply.github.com"
  if ! run_check "$AGENT"; then
    good_miss=$((good_miss + 1))
  fi
  write_commit "$SHA" false "$BAD_LONG" "$AGENT" "$AGENT" "$AGENT" \
    "${AGENT}@users.noreply.github.com" "$AGENT" "${AGENT}@users.noreply.github.com"
  if run_check "$AGENT"; then
    bad_pass=$((bad_pass + 1))
  fi
done
if [ "$good_miss" -eq 0 ]; then
  ok "50 long attributed commits accepted"
else
  no "50 long attributed commits accepted" "refused ${good_miss} of 50"
fi
if [ "$bad_pass" -eq 0 ]; then
  ok "50 long unattributed commits refused"
else
  no "50 long unattributed commits refused" "accepted ${bad_pass} of 50"
fi

echo
if [ "$FAIL" -eq 0 ]; then
  echo "all tests passed (${PASS})"
else
  echo "${FAIL} test(s) failed, ${PASS} passed"
fi
[ "$FAIL" -eq 0 ]
