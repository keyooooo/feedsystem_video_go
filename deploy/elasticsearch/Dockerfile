# syntax=docker/dockerfile:1.7
#
# Local development & learning Elasticsearch 8.x image with INFINI Labs IK analyzer.
# Override IK_PLUGIN_URL with a local mirror or offline archive when needed:
#   docker compose --profile search build --build-arg IK_PLUGIN_URL=... elasticsearch

ARG ES_VERSION=8.17.4
FROM docker.elastic.co/elasticsearch/elasticsearch:${ES_VERSION}

ARG ES_VERSION=8.17.4
ARG IK_PLUGIN_URL=https://release.infinilabs.com/analysis-ik/stable/elasticsearch-analysis-ik-${ES_VERSION}.zip

RUN bin/elasticsearch-plugin install --batch "${IK_PLUGIN_URL}"
