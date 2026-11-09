# ProcureChain-BD chaincode-as-a-service image.
#   production time scale (1 day = 86400 s):  docker build -t procurechain-ccaas:real chaincode/
#   accelerated demo (1 day = 5 s):           docker build --build-arg GO_TAGS=demotime -t procurechain-ccaas:demo chaincode/
#   showcase (1 day = 20 s):                  docker build --target showcase -t procurechain-ccaas:showcase chaincode/
# Never ship the demotime or showcase image to production. The production image stays the last (default) stage.

FROM golang:1.27.3-alpine3.24@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18 AS build
ARG GO_TAGS=""
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags="-s -w" -tags "${GO_TAGS}" -o /out/procurechain .

FROM build AS build-showcase
RUN CGO_ENABLED=0 GOOS=linux go build -buildvcs=false -trimpath -ldflags="-s -w" -tags showcasetime -o /out/procurechain .

FROM alpine:3.24.3@sha256:be2656061b536c1883c4034790e21d0a09c5aaaf51968b89368a3c0371ea2c9a AS showcase
RUN addgroup -S -g 10001 cc && adduser -S -u 10001 -G cc -H -s /sbin/nologin cc
COPY --from=build-showcase /out/procurechain /procurechain
USER 10001:10001
EXPOSE 9999
ENTRYPOINT ["/procurechain"]

FROM alpine:3.24.3@sha256:be2656061b536c1883c4034790e21d0a09c5aaaf51968b89368a3c0371ea2c9a
RUN addgroup -S -g 10001 cc && adduser -S -u 10001 -G cc -H -s /sbin/nologin cc
COPY --from=build /out/procurechain /procurechain
USER 10001:10001
EXPOSE 9999
ENTRYPOINT ["/procurechain"]
