FROM node:26.10.0 AS builder-web
COPY cluster/portal/portal/web/package /build
RUN cd /build && npm ci && npm run build

FROM golang:1.27.5 AS builder
RUN mkdir /build
ADD . /build/
WORKDIR /build
COPY --from=builder-web /build/dist /build/cluster/portal/portal/web
RUN make build-portal
FROM alpine:3.25 AS certs
RUN apk --no-cache add ca-certificates

FROM gcr.io/distroless/static-debian13
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 3454:65533
COPY --from=builder /build/bin/cordium-portal /app/
ENTRYPOINT ["/app/cordium-portal"]
