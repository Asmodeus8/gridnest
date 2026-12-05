FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/gridnest ./cmd/gridnest \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/nodesim ./cmd/nodesim  && mkdir -p /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ /usr/local/bin/
COPY --from=build --chown=65532:65532 /data /data
COPY gridnest.example.yaml /etc/gridnest/gridnest.yaml
ENV TZ=Africa/Lagos
EXPOSE 8080 1883
ENTRYPOINT ["/usr/local/bin/gridnest", "-config", "/etc/gridnest/gridnest.yaml", "-data", "/data"]
