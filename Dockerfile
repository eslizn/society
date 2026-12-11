# syntax=docker/dockerfile:1

FROM node:26.13.1-bookworm-slim AS assets
WORKDIR /app

COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY . .
RUN npm run build

FROM golang:1.27.3-bookworm AS build
WORKDIR /app

COPY go.mod go.sum ./
COPY panel/go.mod panel/go.sum panel/
RUN go mod download

COPY . .
COPY --from=assets /app/public/build ./public/build
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /app/app .

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata supervisor su-exec sqlite \
    && addgroup -S app \
    && adduser -S -G app -h /app app \
    && mkdir -p /data \
    && chown -R app:app /app /data

WORKDIR /app

COPY --from=build --chown=app:app /app/app ./app
COPY --from=build --chown=app:app /app/public ./public
COPY --from=build --chown=app:app /app/storage ./storage
COPY --chown=app:app deploy/entrypoint.sh /usr/local/bin/entrypoint
COPY --chown=app:app deploy/supervisord.conf /etc/supervisord.conf

RUN chmod 0755 /app/app /usr/local/bin/entrypoint

EXPOSE 8080

# The entrypoint starts as root only to claim the Fly volume; supervisor then
# runs each application process as the unprivileged `app` user.
ENTRYPOINT ["/usr/local/bin/entrypoint"]
CMD ["/usr/bin/supervisord", "-c", "/etc/supervisord.conf"]
