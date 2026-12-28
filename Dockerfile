FROM golang:1.26-alpine AS builder
RUN apk update && apk add make git
WORKDIR /dungbeetle/
COPY ./ ./
ENV CGO_ENABLED=0 GOOS=linux
RUN make build

FROM alpine:latest AS deploy
RUN apk --no-cache add ca-certificates
COPY --from=builder /dungbeetle/dungbeetle ./
RUN mkdir -p /opt/config
COPY --from=builder /dungbeetle/cmd/config.sample.toml /opt/config/dungbeetle.toml

# Put dungbeetle.toml and your .sql files in here.
VOLUME ["/opt/config/"]

EXPOSE 6060

CMD ["./dungbeetle", "--config", "/opt/config/dungbeetle.toml", "--sql-directory", "/opt/config/sql", "--server", "0.0.0.0:6060"]
