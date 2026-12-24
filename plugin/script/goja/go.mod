module github.com/eslizn/society/plugin/script/goja

go 1.27

toolchain go1.27.5

require (
	github.com/dop251/goja v0.0.0-20261223170002-9bf72d1ec554
	github.com/eslizn/society/core v0.0.0
)

require (
	github.com/argos-io/argos/core v0.0.0-20261222130251-d398b8e29f50 // indirect
	github.com/dlclark/regexp2/v2 v2.11.0 // indirect
	github.com/go-sourcemap/sourcemap v2.1.3+incompatible // indirect
	github.com/google/pprof v0.0.0-20230207041349-798e818bf904 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace github.com/eslizn/society/core => ../../../core
