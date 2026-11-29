# syntax=docker/dockerfile:1
FROM golang:1.27.4-bookworm@sha256:4fa7c968ba93f1635670522dbb01a2c78150443e1385746924566079f36570ea AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/image-upload-example/*.go ./cmd/image-upload-example/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/image-upload-example ./cmd/image-upload-example

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/image-upload-example /app/image-upload-example
EXPOSE 8080
ENTRYPOINT ["/app/image-upload-example"]
