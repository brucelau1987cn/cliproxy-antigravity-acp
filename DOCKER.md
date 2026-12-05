# Docker Compose 部署与升级（维护分支）

本 Fork 增加模型启用/屏蔽、官方 CLI 版本检查/更新和 GHCR 镜像。
仅支持 Linux amd64。官方 CLI 是 Google 的独立软件，**不打包进公开镜像**；首次启动从官方服务器下载并校验官方 SHA-512，存入 `state/home/.cpa-cli/`。首次启动需要能访问 Google 下载服务器，普通镜像升级不强制升级 CLI。

## 新装完整 CPA + Bridge

```bash
git clone https://github.com/brucelau1987cn/cliproxy-antigravity-acp.git
cd cliproxy-antigravity-acp
sudo python3 scripts/init-compose.py --full
docker compose -f compose.full.yaml pull
docker compose -f compose.full.yaml up -d
docker compose -f compose.full.yaml ps
```

默认只监听 `127.0.0.1:8317`，通过 SSH 转发或自己受保护的反向代理访问。`config.yaml` 自动生成的管理密钥/API Key 仅在该文件中，不写入日志。主面板 `/management.html`；插件独立管理页 `/v0/resource/plugins/antigravity-acp/overview`。用 CPA 管理密钥连接，在页面添加 OAuth 账号。没有账号时健康检查正常，但模型发现/聊天需要有效官方授权。

需要绑定其他地址时，在 `.env` 明确设置 `ACP_BIND` 和 `ACP_PORT`；请先做好网络访问控制。

## 升级（无需本地编译）

```bash
docker compose -f compose.full.yaml pull
docker compose -f compose.full.yaml up -d
```

Bridge 和 CPA 插件镜像一起更新，插件放在 CPA 镜像的 `/opt/acp/plugins`，不要再用旧的宿主机单文件/插件目录覆盖它。状态、模型规则、Google 账号和内部令牌保留在 `state/`；CPA 配置仍用原来的 `config.yaml`。**不要执行 `down -v` 或删除 `state/`。**

固定版本示例（两个组件必须配套）：

```dotenv
ACP_IMAGE=ghcr.io/brucelau1987cn/cliproxy-antigravity-acp:0.15.1
ACP_CPA_IMAGE=ghcr.io/brucelau1987cn/cliproxy-antigravity-acp:cpa-0.15.1
```

回退镜像：将两个变量改为同一已发布的旧版本，再运行 pull/up；这不会回退持久化 CLI。CLI 回退在管理页单独操作。

## 已有 CPA：只启动 Bridge

不要直接用完整栈接管正在运行的 CPA，也不要覆盖旧配置/挂载。

```bash
sudo python3 scripts/init-compose.py
docker compose pull
docker compose up -d
```

此模式默认复用外部网络 `cpanet`。首次初始化脚本创建它；若使用其他名称，以同一个 `ACP_NETWORK` 环境变量运行初始化与 Compose。已有 CPA 也要加入该网络，并只读挂载 `./state/bridge-token` 到 `/run/antigravity-acp-token`。

要让**已有 CPA 的插件也随 pull 升级**，需将它的镜像切到本 Fork 的 `:cpa-latest`，保留其原端口、账号和配置挂载，并把 CPA 插件目录配置为 `/opt/acp/plugins`。**同时删除 `plugins.configs.antigravity-acp.store.version` 和 `store.release-tag` 旧版本锁定项**，否则 CPA 会忽略镜像中新版本插件；以后也不要在面板中锁定 ACP 插件的文件版本。先备份和核实其他插件：本镜像仅预置 ACP 插件；已有其他插件请保留在额外路径后自行规划合并，不要直接覆盖。若继续使用原 CPA 镜像，则仅更新 Bridge 不会更新它的插件文件。

## 模型策略

管理页连接后自动加载当前账号的官方模型目录，在列表中选择要使用或屏蔽的模型，无需手输模型名称。支持全选/取消全选，保存时使用官方返回的准确 ID。加载失败会提示检查 OAuth 登录和连接，不提供猜测模型。白名单模式可以选择零个模型（全部禁用），屏蔽列表优先。只暴露官方当前账号实际可用的 Gemini 模型，不能通过写入名称制造不存在的模型。Chat Completions、Responses、工具与复用会话的新请求均执行服务端策略；已有进行中的请求不强杀。CPA 可能缓存 `/v1/models`，保存规则后按页面提示重新加载 CPA 插件同步目录；即使客户端仍缓存旧模型名，Bridge 仍会阻止调用。

## 官方 CLI 更新

在插件独立管理页的“Antigravity CLI”区域检查版本、从官方来源更新、回退上一个版本。下载验证失败不替换旧版本；更新不触碰 Google 账号或令牌。新进程使用更新版本，已运行的请求可继续完成。镜像只包含更新器，不包含官方 CLI；拉镜像与更新官方 CLI 是两个独立操作。

## 验证与限制

- 健康检查验证带内部认证的 Bridge `/healthz`，不是 Google 授权有效性证明。
- `docker compose pull` 需要 GHCR 可达；首次启动/CLI 更新需要 Google 官方发布服务可达。
- 本仓库发布 Linux amd64 镜像；没有声称 ARM 原生实测。
- 不自动迁移生产实例；未授权账号下不能验证真实 Gemini 对话。
- 旧 README 中从源码复制 `bin/agy` 的流程属于上游旧部署方式；本 Fork 优先使用本文。
