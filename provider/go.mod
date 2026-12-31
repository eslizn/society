module github.com/eslizn/society/provider

go 1.27

toolchain go1.27.5

require (
	github.com/dop251/goja v0.0.0-20261231123138-920737dd7ef2
	github.com/eslizn/society/core v0.1.0
	github.com/eslizn/society/testing/societytest v0.1.0
)

require (
	github.com/dlclark/regexp2/v2 v2.19.0 // indirect
	github.com/go-sourcemap/sourcemap v2.1.3+incompatible // indirect
	github.com/google/pprof v0.0.0-20230207041349-798e818bf904 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace (
	github.com/eslizn/society/core => ../core
	github.com/eslizn/society/testing/societytest => ../testing/societytest
)
