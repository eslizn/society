module github.com/eslizn/society/sdk/connect

go 1.27

toolchain go1.27.5

require (
	github.com/argos-io/argos/core v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core v0.0.0
	github.com/eslizn/society/gen/go v0.0.0
	github.com/eslizn/society/plugin v0.0.0
	github.com/eslizn/society/sdk v0.0.0
	google.golang.org/protobuf v1.36.12
)

replace (
	github.com/argos-io/argos/core => github.com/argos-io/argos/core v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin => github.com/argos-io/argos/plugin v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/codec/proto => github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/testing/argostest => github.com/argos-io/argos/testing/argostest v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core => ../../core
	github.com/eslizn/society/gen/go => ../../gen/go
	github.com/eslizn/society/plugin => ../../plugin
	github.com/eslizn/society/sdk => ..
)
