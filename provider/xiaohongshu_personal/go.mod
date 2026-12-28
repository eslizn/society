module github.com/eslizn/society/provider/xiaohongshu_personal

go 1.27

toolchain go1.27.5

require (
	github.com/eslizn/society/core v0.1.0
	github.com/eslizn/society/testing/societytest v0.1.0
)

replace (
	github.com/eslizn/society/core => ../../core
	github.com/eslizn/society/testing/societytest => ../../testing/societytest
)
