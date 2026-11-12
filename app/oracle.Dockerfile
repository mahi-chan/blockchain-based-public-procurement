# ProcureChain-BD oracle image (static Go binary, non-root, no secrets: keys and state are mounted at run time).
FROM golang:1.27.3-alpine3.24@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/pcbd-oracle ./cmd/pcbd-oracle

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/pcbd-oracle /pcbd-oracle
USER 65532:65532
ENTRYPOINT ["/pcbd-oracle"]
