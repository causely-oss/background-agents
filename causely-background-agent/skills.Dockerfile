# The causely-investigation skill as an OCI artifact, for kagent's built-in
# Claude, Codex and ADK harnesses (AgentTemplate skills[].source.oci).
#
# kagent 1.0.1 materializes skills while it builds an Agent's golden
# snapshot, and gives that build egress to its own control plane only, so a
# git or S3 skill source cannot be fetched there. An OCI source is pulled and
# mounted by Substrate instead, like the harness image. The Hermes image
# bakes the same directory in (hermes/Dockerfile), so every variant reads one skill.
#
#   make push-skills SKILLS_IMAGE=<registry>/causely-investigator-skills
#   then pin skills[].source.oci in deploy/kagent/{claude,codex,adk}/agent.yaml
FROM scratch
COPY skills /skills
