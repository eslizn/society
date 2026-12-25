# syntax=docker/dockerfile:1

FROM golang:1.27 AS builder

WORKDIR /src
COPY go.work go.work.sum* ./
COPY core/go.mod core/go.sum* ./core/
COPY gen/go/go.mod gen/go/go.sum* ./gen/go/
COPY sdk/go.mod sdk/go.sum* ./sdk/
COPY sdk/connect/go.mod sdk/connect/go.sum* ./sdk/connect/
COPY plugin/go.mod plugin/go.sum* ./plugin/
COPY plugin/bridge/ws/go.mod plugin/bridge/ws/go.sum* ./plugin/bridge/ws/
COPY plugin/script/goja/go.mod plugin/script/goja/go.sum* ./plugin/script/goja/
COPY plugin/storage/cbs/go.mod plugin/storage/cbs/go.sum* ./plugin/storage/cbs/
COPY provider/mock/go.mod provider/mock/go.sum* ./provider/mock/
COPY provider/remote/go.mod provider/remote/go.sum* ./provider/remote/
COPY provider/telegram/go.mod provider/telegram/go.sum* ./provider/telegram/
COPY provider/wechat_oa/go.mod provider/wechat_oa/go.sum* ./provider/wechat_oa/
COPY provider/x/go.mod provider/x/go.sum* ./provider/x/
COPY provider/tiktok/go.mod provider/tiktok/go.sum* ./provider/tiktok/
COPY testing/societytest/go.mod testing/societytest/go.sum* ./testing/societytest/
COPY tools/dev/go.mod tools/dev/go.sum* ./tools/dev/
COPY cmd/society/go.mod cmd/society/go.sum* ./cmd/society/

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/society ./cmd/society

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/society /society

EXPOSE 8080 8081
ENTRYPOINT ["/society"]
CMD ["serve", "--listen", "0.0.0.0:8080"]
