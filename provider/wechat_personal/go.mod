module github.com/eslizn/society/provider/wechat_personal

go 1.27

toolchain go1.27.5

require (
	github.com/eslizn/society/core v0.1.0
	github.com/eslizn/society/testing/societytest v0.1.0
	github.com/maruel/rs v1.1.0
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e
	github.com/tuotoo/qrcode v0.0.0-20261116095326-307ed3bbb09d
	golang.org/x/image v0.49.0
	google.golang.org/protobuf v1.36.12
)

require (
	golang.org/x/text v0.45.0 // indirect
	rsc.io/qr v0.2.0 // indirect
)

replace (
	github.com/eslizn/society/core => ../../core
	github.com/eslizn/society/testing/societytest => ../../testing/societytest
)
