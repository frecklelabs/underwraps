FROM scratch AS staging-profile
COPY web/tests/staging-profile.mjs web/tests/smoke-lists.mjs /profile/

FROM mirror.gcr.io/library/golang:1.27.5@sha256:37686fa81fa4501a1e0256f921bdf0a0bb0a6792a177a3f48800dad698666a3c AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
FROM source AS preview-build
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/product-preview ./cmd/product-preview
FROM gcr.io/distroless/static-debian13:nonroot AS product-preview
COPY --from=preview-build /out/product-preview /product-preview
USER 65532:65532
ENTRYPOINT ["/product-preview"]

FROM source AS build
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/underwraps ./cmd/underwraps
FROM gcr.io/distroless/static-debian13:nonroot AS staging-bundle
COPY --from=build /out/underwraps /underwraps
COPY --from=preview-build /out/product-preview /product-preview
COPY --from=staging-profile /profile /profile
COPY --from=build /src/web/package.json /staging-package.json
USER 65532:65532
ENTRYPOINT ["/underwraps"]

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/underwraps /underwraps
USER 65532:65532
ENTRYPOINT ["/underwraps"]
