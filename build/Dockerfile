# kaio-server image (ADR-0018): the static kaio binary on distroless,
# non-root. The build context holds only the binaries, one directory per
# architecture (make image, make release-image).
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG TARGETARCH
COPY linux-${TARGETARCH}/kaio /usr/local/bin/kaio
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/kaio"]
CMD ["server"]
