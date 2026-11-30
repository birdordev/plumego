ARG CLOUD_MANAGER_NODE_IMAGE=node:24-bookworm-slim
ARG CLOUD_MANAGER_GO_IMAGE=golang:1.26-bookworm

FROM --platform=$BUILDPLATFORM ${CLOUD_MANAGER_NODE_IMAGE} AS console
WORKDIR /console
COPY reference/with-cloud-manager/app/handlers/console/web/package*.json ./
RUN npm ci --include=dev
COPY reference/with-cloud-manager/app/handlers/console/web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM ${CLOUD_MANAGER_GO_IMAGE} AS server
ENV GOWORK=off GOTOOLCHAIN=local
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src/reference/with-cloud-manager
COPY go.mod /src/go.mod
COPY reference/with-cloud-manager/go.mod reference/with-cloud-manager/go.sum ./
RUN go mod download
COPY . /src/
COPY --from=console /console/_embedded/ ./app/handlers/console/web/_embedded/
ARG TARGETOS
ARG TARGETARCH
ARG REVISION
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build \
    -buildvcs=true -mod=readonly -tags timetzdata -trimpath -o /out/cloud-manager ./cmd/cloud-manager
RUN go version -m /out/cloud-manager | awk -v revision="$REVISION" '\
    $1 == "build" && $2 == "vcs.revision=" revision { matched = 1 } \
    $1 == "build" && $2 == "vcs.modified=false" { clean = 1 } \
    END { exit !(revision != "" && matched && clean) }'

FROM scratch
ARG REVISION
LABEL org.opencontainers.image.revision="$REVISION"
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /out/cloud-manager /bin/cloud-manager
USER 65532:65532
ENV CLOUD_MANAGER_LISTEN_ADDR=0.0.0.0:8096
EXPOSE 8096
ENTRYPOINT ["/bin/cloud-manager"]
CMD ["api"]
