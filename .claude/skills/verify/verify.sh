#!/usr/bin/env bash
# Run the checks that match the files changed on this branch.
# Usage: bash .claude/skills/verify/verify.sh [--all]
# Prints PASS/FAIL/SKIP per check and a final "Verified:" line.
# Exits non-zero if any check failed.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 1

ALL=0
[ "${1:-}" = "--all" ] && ALL=1

# --- Changed files: branch commits + staged + unstaged + untracked ---------
base=""
for ref in origin/main main; do
  if git rev-parse --verify -q "$ref" >/dev/null; then
    base=$(git merge-base HEAD "$ref" 2>/dev/null) && break
  fi
done
changed=$(
  {
    [ -n "$base" ] && git diff --name-only "$base"...HEAD
    git diff --name-only HEAD
    git ls-files --others --exclude-standard
  } 2>/dev/null | sort -u
)

has() { # has <extended regex>: true if --all or any changed file matches
  [ "$ALL" = 1 ] && return 0
  grep -Eq "$1" <<<"$changed"
}

if [ "$ALL" = 0 ] && [ -z "$changed" ]; then
  echo "No changes found against ${base:-HEAD}. Nothing to verify."
  echo "Verified: none (no changes)"
  exit 0
fi

# --- Runner -----------------------------------------------------------------
passed=()
failed=()
skipped=()
log_dir=$(mktemp -d)

run() { # run <name> <command...>
  local name=$1; shift
  local log="$log_dir/$name.log"
  printf '%-22s ' "$name"
  local start=$SECONDS
  if "$@" >"$log" 2>&1; then
    echo "PASS ($((SECONDS - start))s)"
    passed+=("$name")
  else
    echo "FAIL ($((SECONDS - start))s)"
    failed+=("$name")
    echo "---- last 40 lines of $name ($log) ----"
    tail -n 40 "$log"
    echo "----"
  fi
}

skip() { # skip <name> <reason>
  printf '%-22s SKIP (%s)\n' "$1" "$2"
  skipped+=("$1")
}

gofmt_check() {
  local files
  files=$(git ls-files --cached --others --exclude-standard '*.go' | while read -r f; do [ -f "$f" ] && echo "$f"; done | xargs gofmt -l)
  if [ -n "$files" ]; then
    echo "Not gofmt-formatted (run: make fmt):"
    echo "$files"
    return 1
  fi
}

lint() { gofmt_check && go vet ./... && make -s golangci-lint && ./bin/golangci-lint run ./...; }

# A usable model: stored provider credentials (managed by `caretz auth`), or a
# real ad hoc OPENAI_API_KEY. "noset" is the placeholder default, not a key.
has_model() {
  [ -s "$HOME/.config/caretz/credentials.json" ] && return 0
  [ -n "${OPENAI_API_KEY:-}" ] && [ "${OPENAI_API_KEY}" != "noset" ]
}

echo "Changed files: $(wc -l <<<"$changed" | tr -d ' ')  (base: ${base:-none})"
echo

# --- Go code ----------------------------------------------------------------
if has '\.go$|(^|/)go\.(mod|sum)$|^Makefile$'; then
  run lint lint
  run build make -s build
  run unit go test ./... -count=1
  run e2e go test -tags e2e ./e2e/... -count=1
fi

if has '^bench/'; then
  run bench make -s test-bench
fi

# --- Sandbox: this OS here, the other OS in CI -------------------------------
if has '^internal/sandbox/'; then
  case "$(uname -s)" in
    Darwin) run sandbox-darwin make -s test-sandbox-darwin ;;
    Linux)
      if command -v docker >/dev/null && docker info >/dev/null 2>&1; then
        run sandbox-linux make -s test-sandbox-linux
      else
        run sandbox-linux env CARETZ_RUN_SANDBOX_INTEGRATION=1 go test ./internal/sandbox -count=1
      fi ;;
  esac
fi

# --- Docs -------------------------------------------------------------------
if has '\.md$|^docs/|^site/|^\.doccheck/'; then
  run doccheck make -s doccheck
fi

# --- Real-model e2e (local only, needs a provider) ---------------------------
if has '^internal/(context|agent)/compaction|^internal/slashcmd/(goal_)?compact'; then
  if has_model; then run compaction-e2e make -s test-compaction-e2e
  else skip compaction-e2e "no model configured"; fi
fi

if has '^internal/skills/'; then
  if has_model; then run skills-e2e make -s test-skills-e2e
  else skip skills-e2e "no model configured"; fi
fi

# --- Summary ----------------------------------------------------------------
join() { local IFS=,; echo "$*"; }
echo
if [ ${#passed[@]} -eq 0 ] && [ ${#failed[@]} -eq 0 ]; then
  echo "No checks matched these changes."
  echo "Verified: none"
  exit 0
fi
line="Verified: $(join ${passed[@]+"${passed[@]}"})"
[ ${#passed[@]} -eq 0 ] && line="Verified: none"
[ ${#failed[@]} -gt 0 ] && line="$line; FAILED: $(join ${failed[@]+"${failed[@]}"})"
[ ${#skipped[@]} -gt 0 ] && line="$line; skipped: $(join ${skipped[@]+"${skipped[@]}"})"
echo "$line"
[ ${#failed[@]} -eq 0 ] && rm -rf "$log_dir"
[ ${#failed[@]} -eq 0 ]
