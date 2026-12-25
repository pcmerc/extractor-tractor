#!/bin/sh
# Renews the lock files of the Python worker from worker/pyproject.toml.
set -eu
cd "$(dirname "$0")/../worker"
lock() { uv pip compile "$@" --universal --python-version 3.11 --generate-hashes --quiet; }
lock pyproject.toml --no-sources -o requirements.lock
# The same versions, but PyTorch without GPU support, from its own index.
lock pyproject.toml -c requirements.lock -o requirements-cpu.lock
lock requirements-test.in -c requirements.lock -o requirements-test.lock
