PROTO_SRC  := proto/agentkeeper/v1/agentkeeper.proto
PY_OUT     := sdk/python/agentkeeper/gen

.PHONY: proto proto-go proto-python install smoke clean

proto: proto-go proto-python

# Go: buf drives protoc-gen-go and protoc-gen-go-grpc via buf.gen.yaml.
# Requires: buf, protoc-gen-go, protoc-gen-go-grpc (see SETUP.md).
proto-go:
	buf generate --template buf.gen.yaml

# Python: runs inside the sdk/python uv venv.
# Run `make install` first to create the venv with grpcio-tools.
proto-python:
	cd sdk/python && uv run python -m grpc_tools.protoc \
		-I ../../proto \
		--python_out=agentkeeper/gen \
		--grpc_python_out=agentkeeper/gen \
		--pyi_out=agentkeeper/gen \
		../../$(PROTO_SRC)
	cd sdk/python && uv run python -c "open('agentkeeper/gen/__init__.py', 'a').close()"

# Create the sdk/python venv and install all dependencies including dev group.
install:
	cd sdk/python && uv sync --group dev

# Build the daemon binary.
build:
	cd daemon && go build ./cmd/agentkeeper

# Run smoke tests against a freshly started daemon.
# Requires: grpcurl on PATH. Builds the daemon first.
smoke: build
	bash scripts/smoke.sh

clean:
	rm -rf daemon/gen $(PY_OUT)
