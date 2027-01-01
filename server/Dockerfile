# The image of the server. build-image.sh puts the files together.
FROM gcr.io/distroless/static-debian13:nonroot
COPY . /
ENV HYPERSPANNER_LISTEN=:8080
EXPOSE 8080
# A number, since Kubernetes cannot tell from a name that it is not root.
USER 65532:65532
ENTRYPOINT ["/hyperspanner-server"]
