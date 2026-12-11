# syntax=docker/dockerfile:1
FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd/image-upload-example/*.go ./cmd/image-upload-example/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/image-upload-example ./cmd/image-upload-example

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/image-upload-example /app/image-upload-example
EXPOSE 8080
ENTRYPOINT ["/app/image-upload-example"]
