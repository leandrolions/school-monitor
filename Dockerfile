FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go test ./...
RUN CGO_ENABLED=1 go build -trimpath -o /school-monitor .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata && rm -rf /var/lib/apt/lists/* && useradd -u 10001 -m monitor && mkdir /data && chown monitor:monitor /data
COPY --from=build /school-monitor /usr/local/bin/school-monitor
USER monitor
ENV DATA_DIR=/data TZ=America/Argentina/Buenos_Aires
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["school-monitor"]
CMD ["monitor"]
