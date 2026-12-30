# A disposable SSH host with stand-in agents, for tests only.
FROM debian:13-slim
RUN apt-get update && apt-get install -y --no-install-recommends openssh-server git procps fish && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /run/sshd && useradd -m -s /bin/bash dev && echo 'dev:lomus-test' | chpasswd \
 && useradd -m -s /usr/bin/fish fishy && install -d -o dev -g dev -m 700 /home/dev/.ssh && install -d -o fishy -g fishy -m 700 /home/fishy/.ssh
COPY agent.sh /usr/local/bin/claude
RUN chmod 755 /usr/local/bin/claude && cp /usr/local/bin/claude /usr/local/bin/codex && cp /usr/local/bin/claude /usr/local/bin/pi
CMD ["/usr/sbin/sshd", "-D", "-e"]
