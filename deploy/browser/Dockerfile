FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    chromium \
    fonts-liberation \
    fonts-noto-color-emoji \
    fonts-noto-core \
    openbox \
    socat \
    tini \
    x11vnc \
    xvfb \
  && rm -rf /var/lib/apt/lists/* \
  && groupadd -g 10001 chrome \
  && useradd -u 10001 -g 10001 -d /tmp/home -s /usr/sbin/nologin chrome \
  && mkdir -p /etc/chromium/policies/managed /etc/xdg/openbox /profile \
  && chown 10001:10001 /profile

COPY policies.json /etc/chromium/policies/managed/exorails.json
COPY openbox-rc.xml /etc/xdg/openbox/rc.xml
COPY entrypoint.sh /usr/local/bin/browser-entrypoint

RUN chmod 0644 /etc/chromium/policies/managed/exorails.json /etc/xdg/openbox/rc.xml \
  && chmod 0755 /usr/local/bin/browser-entrypoint

USER 10001:10001
WORKDIR /tmp

EXPOSE 9223 5900

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/browser-entrypoint"]
