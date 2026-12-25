#!/usr/bin/env bash
# Renews the lock files of the Python worker from worker/pyproject.toml.
#
# There is one lock file per kind of GPU, because PyTorch has a separate build
# for each. All of them use the same versions. Those builds, and some packages
# that only they need, come from PyTorch's own index. They are named here one by
# one, because PyPI has unrelated packages under some of the same names.
set -euo pipefail
cd "$(dirname "$0")/../worker"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

ROCM=10.2 # must be one that https://download.pytorch.org/whl has for this PyTorch
CUDA=cu132 # only for Windows; elsewhere PyPI has PyTorch for NVIDIA

linux="sys_platform == 'linux'" windows="sys_platform == 'win32'"
# Intel Macs are left out on purpose: PyTorch dropped them after 2.2, and
# including them drags every other platform down to that old release.
mac="sys_platform == 'darwin' and platform_machine == 'arm64'"

compile() {
	uv pip compile "$@" --universal --python-version 3.11 --generate-hashes --custom-compile-command scripts/lock-python.sh --quiet
}

# lock FILE INDEX "ENVIRONMENT|..." PACKAGE... writes one lock file. The
# packages are taken from INDEX; "PACKAGE @ MARKER" does so only where MARKER
# applies, and "PACKAGE==VERSION" also adds a requirement.
lock() {
	local file=$1 index=$2 environments=$3 package name marker
	shift 3
	mkdir -p "$work/$file"
	{
		sed '/^dependencies = \[/q' pyproject.toml
		for package in "$@"; do [[ ${package%% @ *} != *==* ]] || echo "    \"$package\","; done
		sed '1,/^dependencies = \[/d' pyproject.toml
		echo "environments = [\"${environments//|/\", \"}\"]"
		# This one only works out what else to install, by running code.
		echo "override-dependencies = [\"rocm ; sys_platform == 'none'\"]"
		echo "[tool.uv.sources]"
		for package in "$@"; do
			name=${package%% @ *} marker=
			[[ $package != *' @ '* ]] || marker=", marker = \"${package#* @ }\""
			echo "${name%%==*} = [{ index = \"pytorch\"$marker }]"
		done
		printf '[[tool.uv.index]]\nname = "pytorch"\nurl = "https://download.pytorch.org/whl/%s"\nexplicit = true\n' "$index"
	} >"$work/$file/pyproject.toml"
	# The versions in the present lock file are kept where they still fit.
	[[ ! -e $file ]] || cp "$file" "$work/$file/"
	local constraints=()
	if [[ $file != requirements.lock ]]; then
		# The versions of the first lock file, without the "+cu132" of a build.
		sed -nE 's/^([a-z][^ ]*==[^+ ]+)(\+[^ ]+)?( ;[^\]*).*/\1\3/p' requirements.lock >"$work/$file/versions.txt"
		constraints=(-c versions.txt)
	fi
	# Triton is a compiler for a PyTorch feature that the worker doesn't use.
	(cd "$work/$file" && compile pyproject.toml "${constraints[@]}" -o "$file" \
		--no-emit-package triton --no-emit-package triton-rocm --no-emit-package triton-xpu)
	cp "$work/$file/$file" .
}

lock requirements.lock "$CUDA" "$linux|$windows|$mac" "torch @ $windows"
lock requirements-cpu.lock cpu "$linux|$windows|$mac" "torch @ $linux or $windows"

# AMD has one more package for each generation of chips. setup installs only
# those that are needed. Listed are the chips that PyTorch has code for, which
# torch.cuda.get_arch_list() tells.
chips=(908 90a 942 950 1030 1100 1101 1102 1103 1150 1151 1200 1201 1250)
chips=("${chips[@]/#/rocm-sdk-device-gfx}")
chips=("${chips[@]/%/==$ROCM.*}")
lock requirements-rocm.lock "rocm$ROCM" "$linux and platform_machine == 'x86_64'" torch "triton-rocm==3.9.*" \
	"rocm-sdk-core==$ROCM.*" "rocm-sdk-libraries==$ROCM.*" "${chips[@]}"
lock requirements-xpu.lock xpu "$linux and platform_machine == 'x86_64'|$windows and platform_machine == 'AMD64'" torch "triton-xpu==3.9.*"

compile requirements-test.in -c requirements.lock -o requirements-test.lock
