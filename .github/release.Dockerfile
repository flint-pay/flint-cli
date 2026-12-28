FROM gcr.io/distroless/static-debian12:nonroot@sha256:f5b485ea962d9bd1186b2f6b3a061191539b905b82ec395de78cbfae51f20e35
ARG TARGETARCH
COPY ${TARGETARCH}/flint /usr/local/bin/flint
COPY THIRD_PARTY_NOTICES /usr/share/licenses/flint/THIRD_PARTY_NOTICES
ENV FLINT_CLI_CONTAINER=true
ENTRYPOINT ["/usr/local/bin/flint"]
