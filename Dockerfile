FROM scratch AS staging-profile
COPY web/tests/staging-profile.mjs web/tests/smoke-lists.mjs /profile/

FROM mirror.gcr.io/library/golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS source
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
