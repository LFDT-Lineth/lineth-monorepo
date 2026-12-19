#!/bin/bash

# Enable fail-fast behavior
set -e

source ./versions.env

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"

mkdir -p ./tmp
pushd ./tmp

echo "BESU_VERSION=$BESU_VERSION"
echo "LOCAL_BESU_ZIP_PATH=$LOCAL_BESU_ZIP_PATH"
echo "LOCAL_SEQUENCER_DIST_FOLDER: $LOCAL_SEQUENCER_DIST_FOLDER"
echo "LOCAL_TRACER_DIST_FOLDER: $LOCAL_TRACER_DIST_FOLDER"
echo "LOCAL_SHOMEI_DIST_FOLDER: $LOCAL_SHOMEI_DIST_FOLDER"

if [ -z "$BESU_VERSION" ]; then
  echo "Please provide besu version in env BESU_VERSION"
  exit 1
fi

if [ -z "$LOCAL_BESU_ZIP_PATH" ] || [ ! -f "$LOCAL_BESU_ZIP_PATH" ]; then
  echo "Please provide a valid file path for the besu distribution tar gzip file in env LOCAL_BESU_ZIP_PATH"
  exit 1
fi

if [ -z "$LOCAL_SEQUENCER_DIST_FOLDER" ]; then
  echo "Please provide a valid path for the sequencer plugin distribution folder in env LOCAL_SEQUENCER_DIST_FOLDER"
  exit 1
fi

if [ -z "$LOCAL_TRACER_DIST_FOLDER" ]; then
  echo "Please provide a valid path for the tracer plugin distribution folder in env LOCAL_TRACER_DIST_FOLDER"
  exit 1
fi
if [ -z "$LOCAL_SHOMEI_DIST_FOLDER" ]; then
  echo "Please provide a valid path for the besu-shomei-plugin distribution folder in env LOCAL_SHOMEI_DIST_FOLDER"
  exit 1
fi

echo "using local besu tar.gz: $LOCAL_BESU_ZIP_PATH"
cp $LOCAL_BESU_ZIP_PATH .
tar -xvf $(basename "$LOCAL_BESU_ZIP_PATH")
mv besu-$BESU_VERSION ./besu

# tar preserves the archive's mtimes, so every extracted file lands with the same
# timestamp (often epoch 0 for Gradle distTar output). BuildKit's local-context
# content dedup keys blobs on (path, mtime, size); a script whose content changed
# but whose size is identical to the previous build (e.g. bin/besu-untuned) is then
# NOT re-transferred, and the stale blob is baked into the image even with
# --no-cache. Touch every extracted file so mtimes differ across builds and the
# context differ picks up real content changes.
# Without this line, subsequent image build with besuCommit updated might lead
# to runtime java.lang.ClassNotFoundException
find ./besu -exec touch {} +

echo "copying the versions.env to the container as versions.txt"
cp ../versions.env ./besu/versions.txt

mkdir -p ./besu/plugins
cd ./besu/plugins

echo "using JAR files under local sequencer distribution folder: $LOCAL_SEQUENCER_DIST_FOLDER"
cp -a $LOCAL_SEQUENCER_DIST_FOLDER/. .

echo "using JAR files under local tracer distribution folder: $LOCAL_TRACER_DIST_FOLDER"
cp -a $LOCAL_TRACER_DIST_FOLDER/. .

## Temporarily disabled the fetch of staterecovery plugin
## as the plugin needed to release with besu >= 26.8.1 with Vertx v5
# echo "getting linea_staterecovery_plugin_version: $LINETH_STATERECOVERY_PLUGIN_VERSION"
# wget -nv https://github.com/LFDT-Lineth/lineth-monorepo/releases/download/linea-staterecovery-v$LINETH_STATERECOVERY_PLUGIN_VERSION/linea-staterecovery-besu-plugin-v$LINETH_STATERECOVERY_PLUGIN_VERSION.jar

# TEMPORARY: built from source at the commit pinned in gradle/libs.versions.toml (see the shomei
# section of ../../besu/build.gradle); SHOMEI_PLUGIN_VERSION in versions.env names that commit for
# the image's versions.txt. Restore the release download once the port is released.
echo "using JAR files under local besu-shomei-plugin distribution folder: $LOCAL_SHOMEI_DIST_FOLDER (shomei_plugin_version: $SHOMEI_PLUGIN_VERSION)"
cp -a $LOCAL_SHOMEI_DIST_FOLDER/. .

popd

echo "placing the packages, config, profiles together for preparing docker image build"
cd ./linea-besu
cp -r config profiles ../tmp/besu/

echo "copying the Lineth license files"
mkdir -p ../tmp/besu/licenses/lineth
cp "$REPO_ROOT/LICENSE-APACHE" "$REPO_ROOT/LICENSE-MIT" ../tmp/besu/licenses/lineth/
