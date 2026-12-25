module github.com/eslizn/society/cmd/society

go 1.27

toolchain go1.27.5

require (
	github.com/argos-io/argos/core v0.0.0
	github.com/argos-io/argos/plugin v0.0.0
	github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/config/yaml v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/transport/ws v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core v0.0.0
	github.com/eslizn/society/gen/go v0.0.0
	github.com/eslizn/society/plugin v0.0.0
	github.com/eslizn/society/plugin/bridge/ws v0.0.0
	github.com/eslizn/society/plugin/script/goja v0.0.0
	github.com/eslizn/society/plugin/storage/cbs v0.0.0
	github.com/eslizn/society/provider/mock v0.0.0
	github.com/eslizn/society/provider/remote v0.0.0
	github.com/eslizn/society/provider/telegram v0.0.0
	github.com/eslizn/society/provider/tiktok v0.0.0
	github.com/eslizn/society/provider/wechat_oa v0.0.0
	github.com/eslizn/society/provider/x v0.0.0
	github.com/eslizn/society/sdk v0.0.0
	github.com/eslizn/society/sdk/connect v0.0.0
)

require (
	github.com/aws/aws-sdk-go-v2 v1.42.0 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.7.13 // indirect
	github.com/aws/aws-sdk-go-v2/config v1.32.25 // indirect
	github.com/aws/aws-sdk-go-v2/credentials v1.19.24 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.18.29 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.4.29 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.7.29 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.4.30 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.12 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.9.22 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.13.29 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.19.29 // indirect
	github.com/aws/aws-sdk-go-v2/service/s3 v1.104.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.31.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.36.6 // indirect
	github.com/aws/aws-sdk-go-v2/service/sts v1.43.3 // indirect
	github.com/aws/smithy-go v1.27.1 // indirect
	github.com/coder/websocket v1.8.16 // indirect
	github.com/dlclark/regexp2/v2 v2.11.0 // indirect
	github.com/dop251/goja v0.0.0-20261223170002-9bf72d1ec554 // indirect
	github.com/eslizn/cbs v0.0.0-20261216085011-efb645bb01ee // indirect
	github.com/go-sourcemap/sourcemap v2.1.3+incompatible // indirect
	github.com/google/pprof v0.0.0-20230207041349-798e818bf904 // indirect
	golang.org/x/sys v0.40.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace (
	github.com/argos-io/argos/core => github.com/argos-io/argos/core v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin => github.com/argos-io/argos/plugin v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/codec/proto => github.com/argos-io/argos/plugin/codec/proto v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/config/yaml => github.com/argos-io/argos/plugin/config/yaml v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/plugin/transport/ws => github.com/argos-io/argos/plugin/transport/ws v0.0.0-20261222130251-d398b8e29f50
	github.com/argos-io/argos/testing/argostest => github.com/argos-io/argos/testing/argostest v0.0.0-20261222130251-d398b8e29f50
	github.com/eslizn/society/core => ../../core
	github.com/eslizn/society/gen/go => ../../gen/go
	github.com/eslizn/society/plugin => ../../plugin
	github.com/eslizn/society/plugin/bridge/ws => ../../plugin/bridge/ws
	github.com/eslizn/society/plugin/script/goja => ../../plugin/script/goja
	github.com/eslizn/society/plugin/storage/cbs => ../../plugin/storage/cbs
	github.com/eslizn/society/provider/mock => ../../provider/mock
	github.com/eslizn/society/provider/remote => ../../provider/remote
	github.com/eslizn/society/provider/telegram => ../../provider/telegram
	github.com/eslizn/society/provider/tiktok => ../../provider/tiktok
	github.com/eslizn/society/provider/wechat_oa => ../../provider/wechat_oa
	github.com/eslizn/society/provider/x => ../../provider/x
	github.com/eslizn/society/sdk => ../../sdk
	github.com/eslizn/society/sdk/connect => ../../sdk/connect
	github.com/eslizn/society/testing/societytest => ../../testing/societytest
)
