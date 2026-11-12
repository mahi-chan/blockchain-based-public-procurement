# ProcureChain-BD oracle image (static Go binary, non-root, no secrets: keys and state are mounted at run time).
FROM golang:1.27.4-alpine3.24@sha256:0a5f7fe796599ff487605987432e7619ae45beeb2fba4c2ce0b907879932aebf AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags="-s -w" -o /out/pcbd-oracle ./cmd/pcbd-oracle

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/pcbd-oracle /pcbd-oracle
USER 65532:65532
ENTRYPOINT ["/pcbd-oracle"]
