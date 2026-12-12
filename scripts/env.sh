#!/bin/bash
# 版本与上游提交的唯一来源：本地 scripts/build.sh 与 GitHub Actions 都从这里取值，
# 避免 manifest、镜像标签、fpk 文件名、面板版本号出现不一致。
# shellcheck shell=bash

ENV_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

APP_NAME="$(sed -n 's/^appname=//p' "$ENV_ROOT/manifest" | tr -d '[:space:]')"
APP_VERSION="$(sed -n 's/^version=//p' "$ENV_ROOT/manifest" | tr -d '[:space:]')"

# 镜像仓库与标签：正式版用 manifest 版本；dev 分支的构建用 IMAGE_TAG=dev
IMAGE_REPO="${IMAGE_REPO:-ghcr.io/xiaoyuowo/bililivego-fnos}"
IMAGE_TAG="${IMAGE_TAG:-${APP_VERSION}}"
IMAGE="${IMAGE_REPO}:${IMAGE_TAG}"

# 上游 bililive-go 的提交（固定在 Dockerfile 里构建，便于复现）
BILILIVE_COMMIT="${BILILIVE_COMMIT:-d92070a89cbd9880e014eecaa59cff489d32b41f}"
# 编译进 bgo 二进制的版本号，必须用上游的版本号，否则 bgo 内置的自更新会比较错误：
# 若写成应用包版本（1.0.0），bgo 会认为比任何上游版本都新，永远检查不到更新。
# 这里取该提交所在的上游发布版本（该提交在 v0.8.0-rc.11 之后、v0.8.0 之前）。
BILILIVE_VERSION="${BILILIVE_VERSION:-0.8.0-rc.11}"

export APP_NAME APP_VERSION IMAGE_REPO IMAGE_TAG IMAGE BILILIVE_COMMIT BILILIVE_VERSION
