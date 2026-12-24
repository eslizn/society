module github.com/eslizn/society/plugin/bridge/ws

go 1.27

toolchain go1.27.5

require (
	github.com/argos-io/argos/core v0.0.0
	github.com/argos-io/argos/plugin v0.0.0
	github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/transport/ws v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core v0.0.0
	github.com/eslizn/society/gen/go v0.0.0
	google.golang.org/protobuf v1.36.12
)

require github.com/coder/websocket v1.8.16 // indirect

replace (
	github.com/argos-io/argos/core => github.com/argos-io/argos/core v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin => github.com/argos-io/argos/plugin v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/codec/proto => github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/transport/ws => github.com/argos-io/argos/plugin/transport/ws v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/testing/argostest => github.com/argos-io/argos/testing/argostest v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core => ../../../core
	github.com/eslizn/society/gen/go => ../../../gen/go
)
