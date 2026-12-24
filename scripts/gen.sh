#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd -- "${SCRIPT_DIR}/.." && pwd)"

# Ensure GOPATH/bin is on PATH so protoc-gen-go and argos are found reliably.
if command -v go >/dev/null 2>&1; then
  GOPATH_BIN="$(go env GOPATH)/bin"
  if [[ -d "${GOPATH_BIN}" && ":${PATH}:" != *":${GOPATH_BIN}:"* ]]; then
    export PATH="${GOPATH_BIN}:${PATH}"
  fi
fi

CHECK_MODE=0
for arg in "$@"; do
  case "${arg}" in
    --check)
      CHECK_MODE=1
      ;;
    -h|--help)
      echo "Usage: $0 [--check]"
      echo "  Generates Go Protobuf (.pb.go) and Argos stubs (*_argos.gen.go, *.tools.manifest.json)"
      echo "  from api/proto/society/v1/*.proto into gen/go/society/v1/."
      echo "  Pass --check to validate contracts and verify generated artifacts are up to date."
      exit 0
      ;;
    *)
      echo "error: unknown argument: ${arg}" >&2
      exit 2
      ;;
  esac
done

for tool in protoc protoc-gen-go argos; do
  if ! command -v "${tool}" >/dev/null 2>&1; then
    echo "error: required tool '${tool}' not found on PATH" >&2
    exit 1
  fi
done

PROTO_ROOT="${REPO_ROOT}/api/proto"
PROTO_DIR="${PROTO_ROOT}/society/v1"
GEN_MOD_DIR="${REPO_ROOT}/gen/go"
OUT_DIR="${GEN_MOD_DIR}/society/v1"

# Deterministic order: types.proto first, then all *_service.proto sorted in C locale.
PROTO_FILES=()
if [[ -f "${PROTO_DIR}/types.proto" ]]; then
  PROTO_FILES+=("${PROTO_DIR}/types.proto")
fi
while IFS= read -r f; do
  [[ -n "${f}" ]] && PROTO_FILES+=("${f}")
done < <(LC_ALL=C find "${PROTO_DIR}" -maxdepth 1 -type f -name '*_service.proto' | LC_ALL=C sort)

if [[ ${#PROTO_FILES[@]} -eq 0 ]]; then
  echo "error: no .proto files found in ${PROTO_DIR}" >&2
  exit 1
fi

if [[ ${CHECK_MODE} -eq 1 ]]; then
  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "${TMP_DIR}"' EXIT

  mkdir -p "${TMP_DIR}/society/v1"
  protoc \
    -I "${PROTO_ROOT}" \
    --go_out="${TMP_DIR}" \
    --go_opt=module=github.com/eslizn/society/gen/go \
    "${PROTO_FILES[@]}"

  # Compare generated .pb.go files against committed/current gen/go/society/v1/*.pb.go
  expected_pbs=()
  for f in "${PROTO_FILES[@]}"; do
    base="$(basename "${f}" .proto)"
    pb="${base}.pb.go"
    expected_pbs+=("${pb}")
    if [[ ! -f "${OUT_DIR}/${pb}" ]]; then
      echo "error: missing generated file ${OUT_DIR}/${pb} (run ./scripts/gen.sh)" >&2
      exit 1
    fi
    if ! diff -u "${OUT_DIR}/${pb}" "${TMP_DIR}/society/v1/${pb}"; then
      echo "error: ${OUT_DIR}/${pb} is out of date (run ./scripts/gen.sh)" >&2
      exit 1
    fi
  done

  # Ensure no stale .pb.go files exist in OUT_DIR
  while IFS= read -r existing; do
    bn="$(basename "${existing}")"
    found=0
    for exp in "${expected_pbs[@]}"; do
      if [[ "${bn}" == "${exp}" ]]; then
        found=1
        break
      fi
    done
    if [[ ${found} -eq 0 ]]; then
      echo "error: stale generated file ${existing} (remove or regenerate)" >&2
      exit 1
    fi
  done < <(LC_ALL=C find "${OUT_DIR}" -maxdepth 1 -type f -name '*.pb.go' | LC_ALL=C sort)

  # Validate and check Argos stubs & manifests in deterministic order
  for f in "${PROTO_FILES[@]}"; do
    base="$(basename "${f}" .proto)"
    argos validate -I "${PROTO_ROOT}" --input "${f}" >/dev/null
    argos gen \
      -I "${PROTO_ROOT}" \
      --input "${f}" \
      --out "${OUT_DIR}" \
      --pkg societyv1 \
      --base "${base}" \
      --external-types \
      --check >/dev/null
  done

  echo "OK: all ${#PROTO_FILES[@]} proto contracts validated and generated artifacts are up to date."
  exit 0
fi

mkdir -p "${OUT_DIR}"

# 1. Generate standard Protobuf Go message types (.pb.go)
protoc \
  -I "${PROTO_ROOT}" \
  --go_out="${GEN_MOD_DIR}" \
  --go_opt=module=github.com/eslizn/society/gen/go \
  "${PROTO_FILES[@]}"

# 2. Validate and generate Argos Service/Client stubs, Validators, ParamBinders, IR, and Tool Manifests
for f in "${PROTO_FILES[@]}"; do
  base="$(basename "${f}" .proto)"
  argos validate -I "${PROTO_ROOT}" --input "${f}" >/dev/null
  argos gen \
    -I "${PROTO_ROOT}" \
    --input "${f}" \
    --out "${OUT_DIR}" \
    --pkg societyv1 \
    --base "${base}" \
    --external-types >/dev/null
done

echo "Generated Go protobuf and Argos stubs for ${#PROTO_FILES[@]} contracts into ${OUT_DIR}."
