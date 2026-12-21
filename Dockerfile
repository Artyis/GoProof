FROM golang:1.26-bookworm
COPY install.sh /tmp/install.sh
RUN GOPROOF_PREFIX=/usr/local sh /tmp/install.sh
WORKDIR /src
ENV GOCACHE=/tmp/go-build GOMODCACHE=/tmp/go-mod
ENTRYPOINT ["goproof"]
CMD ["scan", "./..."]
