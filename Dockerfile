FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS builder

RUN apk add --no-cache ca-certificates make

# The build context has no .git, so the build information is passed in.
ARG TARGETOS TARGETARCH REVISION BRANCH BUILD_USER BUILD_DATE

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH make build

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /build/bin/vmware-exporter /bin/vmware-exporter

USER 65534:65534
EXPOSE 9169
ENTRYPOINT [ "/bin/vmware-exporter" ]
CMD [ "--config.file=/etc/vmware-exporter/vmware.yml" ]
