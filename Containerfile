# Builds one of our programs into a small image. The program is chosen with a
# build argument, the folder it is in, and "make images" builds all of them:
#
#   nerdctl build -f Containerfile --build-arg PACKAGE=shop/checkout .

# Stage 1: compile. Nothing in this stage ends up in the final image except
# what we copy out of it. Use the same Go version as go.mod.
# golang:1.27.5-trixie
FROM golang@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build

# GOTOOLCHAIN=local: if go.mod asks for a newer Go than this image has, fail
# instead of downloading it.
# CGO_ENABLED=0: make a static binary, because the final image has no C library.
ENV GOTOOLCHAIN=local CGO_ENABLED=0

WORKDIR /src
COPY . .

ARG PACKAGE
# If PACKAGE is not set, stop here with a clear message.
# The cache mounts keep Go's build cache and the downloaded modules between
# builds. They are not in the image. Go checks each module against go.sum.
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/go/pkg/mod \
    go build -trimpath -o /out/program "./${PACKAGE:?set it with --build-arg PACKAGE=<folder>}"

# Stage 2: the image we run. It has CA certificates and time zones, but no
# shell and no package manager. It has no version number, only this tag.
# gcr.io/distroless/static-debian13:nonroot, as of 2026-12-25
FROM gcr.io/distroless/static-debian13@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

COPY --from=build /out/program /program

# A number, not a name: Kubernetes can only check that a number is not root.
USER 65532:65532

# This form runs the program directly, with no shell in between, so it is the
# program that gets SIGTERM.
ENTRYPOINT ["/program"]
