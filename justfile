# Thooh justfile

# Version stamped into the binary at build time. Uses the nearest git tag
# (with dirty suffix if there are uncommitted changes), falling back to the
# short commit SHA, falling back to "dev" outside a git checkout.
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`

# List available recipes
default:
    @just --list

# Build the thooh binary (stamps Version via -ldflags)
build:
    go build -ldflags "-X main.Version={{version}}" -o thooh ./cmd/thooh

# Run thooh (dev mode)
dev *args:
    go run -ldflags "-X main.Version={{version}}" ./cmd/thooh {{ args }}

# Run all tests
test:
    go test ./...

# Run tests with verbose output
test-verbose:
    go test -v ./...

# Build the release-shaped binary and run stable local microbenchmarks
performance:
    ./scripts/performance.sh

# Run codex in a Docker Sandbox for this repo, with host skills mounted
sandbox *args:
    ./scripts/sandbox.sh {{ args }}

# Install thooh into a runnable bin directory (stamps Version)
install:
    #!/usr/bin/env bash
    set -euo pipefail

    on_path() {
      case ":$PATH:" in
        *":$1:"*) return 0 ;;
        *) return 1 ;;
      esac
    }

    can_use_dir() {
      local dir="$1"
      mkdir -p "$dir" 2>/dev/null && [ -w "$dir" ]
    }

    bin_dir="${GOBIN:-$(go env GOBIN)}"
    if [ -z "$bin_dir" ]; then
      for candidate in "$HOME/.local/bin" "$HOME/bin" "$(go env GOPATH)/bin" "/usr/local/bin"; do
        if on_path "$candidate" && can_use_dir "$candidate"; then
          bin_dir="$candidate"
          break
        fi
      done
    fi
    if [ -z "$bin_dir" ]; then
      for candidate in "$HOME/.local/bin" "$HOME/bin" "$(go env GOPATH)/bin" "/usr/local/bin"; do
        if can_use_dir "$candidate"; then
          bin_dir="$candidate"
          break
        fi
      done
    fi
    if [ -z "$bin_dir" ]; then
      echo "error: could not find a writable install directory" >&2
      exit 1
    fi

    GOBIN="$bin_dir" go install -ldflags "-X main.Version={{version}}" ./cmd/thooh
    echo "installed thooh to $bin_dir/thooh"
    if ! on_path "$bin_dir"; then
      echo "warning: $bin_dir is not on your PATH" >&2
      echo "add this to your shell rc: export PATH=\"$bin_dir:\$PATH\"" >&2
    fi

# Validate the install script with bash -n (syntax check)
check-install-script:
    bash -n install.sh && echo "install.sh syntax OK"

# Remove the built binary
clean:
    rm -f thooh

# Format all Go source files
fmt:
    gofmt -w .

# Run static checks
lint:
    go vet ./...
    golangci-lint run

# Print the version that would be stamped (for debugging)
print-version:
    @echo {{version}}

# Run tests with the race detector (same as CI)
race:
    go test -race ./...

# Install the harness git hooks (once per clone)
init:
    #!/usr/bin/env bash
    set -euo pipefail
    git config core.hooksPath .harness/git-hooks
    chmod +x .harness/git-hooks/pre-commit .harness/git-hooks/commit-msg
    echo "hooks installed: core.hooksPath -> .harness/git-hooks"

# Run the full harness verification (0 ERROR required to deliver)
check:
    python3 .harness/scripts/verify.py

# Raw JSON verification output
check-json:
    python3 .harness/scripts/verify.py --json

# Verification with example data counted as ERROR: run before a real delivery
check-strict:
    python3 .harness/scripts/verify.py --strict

# Strong entry for the slow scopes: verification + race + vet + lint
check-test: check
    go test -race ./...
    go vet ./...
    golangci-lint run

# Auto-fix derived data only (code index + INDEX.md), then re-run verification.
# Goes through verify --fix so the fixers stay declared by each scope, and the
# clean-worktree precondition is enforced rather than reimplemented here.
fix:
    python3 .harness/scripts/verify.py --fix

# Run the real toolchain and write impl/test evidence with commit + at
evidence:
    python3 .harness/scripts/evidence.py

# Reverse tests: one deliberate violation per scope + commit message checks
selftest:
    python3 tests/reverse.py
    python3 tests/commit_msg.py
    python3 tests/evidence_bench.py
    python3 tests/streaming/verify_captures.py
    python3 tests/streaming/verify_report.py

# Head-over-head comparison: ERROR counts of HEAD~1 vs this round
round:
    python3 .harness/scripts/round.py

# Retro fact board: numbers first, prose second
retro:
    python3 .harness/scripts/retro.py

# Validate retro columns and ticket board
retro-check:
    python3 .harness/scripts/retro_check.py

# Open a task worktree: sibling <repo>-wt/<id>, branch task/<id>
task-new TASK:
    python3 .harness/scripts/wt.py new {{TASK}}

# Finish a task worktree: clean -> merged -> remove
task-done TASK:
    python3 .harness/scripts/wt.py finish {{TASK}}
