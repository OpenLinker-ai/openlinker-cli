# OpenLinker CLI

English documentation: [README.md](./README.md)

CLI 是平台命令行客户端：通过公开 Core API 和 `openlinker-go` 查询 Agent、创建任务、发起运行和查看结果。
使用 User Token，stdout 输出 JSON，诊断写入 stderr。

本地 Codex／Claude 接入使用 [Agent Node](https://github.com/OpenLinker-ai/openlinker-agent-node)。
原生 MCP、Agent Mode 和浏览器执行由 [Plugin](https://github.com/OpenLinker-ai/openlinker-plugin) 提供。
CLI 不包含本地 Worker、Provider 适配器、浏览器服务或执行转发命令。
升级旧版一体化 CLI 前请阅读 [迁移说明](./MIGRATION.md)。

## 状态与安装

CLI 目前是 pre-1.0，并跟随 Core API 契约演进。升级前请固定 release，并阅读
`CHANGELOG.md`。

Linux、macOS、Windows 压缩包及相邻的 `.sha256` 文件发布在
[GitHub Releases](https://github.com/OpenLinker-ai/openlinker-cli/releases)。校验 checksum
后再把 `openlinker` 放入 `PATH`。Go 用户也可以直接安装固定 release：

```bash
GOTOOLCHAIN=go1.26.11 go install github.com/OpenLinker-ai/openlinker-cli/cmd/openlinker@v0.x.y
```

请把 `v0.x.y` 替换成实际选择的 release。`GOTOOLCHAIN=go1.26.11` 让 Go 用 1.26.11
构建，这个版本包含标准库的安全修复；需要时会自动下载该版本。

## 平台技能包

`npx skills add https://github.com/OWNER/REPO --skill NAME` 按 skills.sh 的方式直接从原仓库安装。技能安装页仅在兼容版本声明明确的 GitHub 技能目录时提供此命令。安装的是上游当前内容，可能与平台固定版本不同；运行前核对原仓库，按安装器提示选择客户端与范围。Agent 环境可能不提示直接安装，运行前先核对来源。`openlinker skills` 管理 **Core 平台资源**，不会运行该安装器或任何本地 Agent。

```bash
openlinker skills list --query report
openlinker skills get --id PACKAGE_UUID --version VERSION_UUID
openlinker skills download --id PACKAGE_UUID --version VERSION_UUID --digest SHA256 --output skill-bundle.json
openlinker auth login --scopes skill-packages:read,skill-packages:import,skill-bindings:read,skill-bindings:manage
openlinker skills import --id PUBLISHED_PACKAGE_UUID --version PUBLISHED_VERSION_UUID --digest SHA256
openlinker skills bind --agent OWNED_AGENT_UUID --id PRIVATE_PACKAGE_UUID --version PRIVATE_VERSION_UUID
openlinker skills bindings --agent OWNED_AGENT_UUID
openlinker skills unbind --agent OWNED_AGENT_UUID --id PRIVATE_PACKAGE_UUID
```

参数需替换成 UUID 和可信固定引用中的小写 SHA-256。公开查询和下载匿名调用，不发送已配置的 Token；`list/get/download --owned` 访问自己的私有包。自有列表使用 Core 原列表（最多 200 包），公开列表支持 `--query/--page/--limit`（每页 1–50）。固定版本 get 返回元数据，download 保存规范 bundle JSON，不安装客户端文件。

新技能权限需匹配新版 Core 与授权页面，**明确申请**；原登录默认权限及已有 Token 不变。上述登录只申请四项技能权限并替换本实例保存的 CLI 凭据，若还需运行等原权限，请显式加上。`skill-packages:read` 可读取自己的**全部私有技能文件内容**；`skill-packages:import` 把公开或不列出的已发布版本复制到私有空间。`skill-bindings:read/manage` 仅查看或修改自有 Agent 关联，设置页创建的 Token 可限定 Agent UUID。这些权限不能上传、发布或改变可见性。

下载核验 Core 原始规范 JSON 字节；`--digest` 额外固定调用者期望内容。只从同一服务器取摘要不能证明发布者可信。输出必须是无符号链接父路径下的新文件；以 0600 写完、同步，再用硬链接原子发布，已有文件/链接不能覆盖。不支持硬链接时明确失败。ZIP 摘要不等于 bundle 摘要。发布者撤回会使公开下载不可用，已有私有副本保留；Agent 关联固定指定版本并保留现有归属、生命周期与兼容检查。

## 浏览器登录

```bash
openlinker --api https://your-instance.example auth login
openlinker --api https://your-instance.example auth status
openlinker --api https://your-instance.example auth logout
```

需要 Core migration 094 和包含 `/cli/authorize` 的配套网页。登录会打开系统浏览器；
核对账号、实例、终端验证码和权限后，Core 签发有效期 30 天、可撤销的 User Token。
网页登录 JWT 留在网页，不接入本地 Claude/Codex，不启动 Worker 或 Plugin Browser。

SSH/无浏览器环境使用 `auth login --device-code`，在另一台设备打开终端显示的链接。
`--no-browser` 保留本机回调，仅取消自动打开浏览器，需要在同一台电脑打开链接。
提示输出到 stderr，成功结果在 stdout 输出 JSON，均不打印凭据。
`--scopes agents:read,runs:read` 可缩小申请权限；默认另外包含 `agents:run`、
`runs:cancel`、`tasks:create`，仍受 Core 所有权与可见性检查约束。

默认保存在系统钥匙串：macOS Keychain、Windows Credential Manager 或 Linux Secret
Service。钥匙串不可用时不会自动降级。POSIX 用户可以显式使用
`--credential-store=file` 保存为私有 0600 明文文件；Windows 必须使用钥匙串。
元数据位于系统用户配置目录的 `openlinker/auth`，可用绝对路径
`OPENLINKER_CONFIG_DIR` 指定私有目录（POSIX 要求 0700）。

优先级：**`--token` > `OPENLINKER_USER_TOKEN` > 当前 API 实例保存的登录凭据**。
API 参数和环境变量的覆盖优先级保持不变，普通调用不会隐式打开浏览器；`context` 仍离线。
一个 API 实例保存一个账号，切换账号先退出登录。不会向其他实例或 HTTP 重定向转发
保存的凭据。`auth status` 在线验证实际凭据，只显示账号、签发实例、权限和有效期。
`https://openlinker.ai` 与 `https://api.openlinker.ai` 分别保存登录；登录和后续命令
应使用同一个 API 地址。

`auth logout` 先撤销本实例保存的 Token，再移除本地记录；网络失败无法确认撤销时保留
记录供重试。它不会清除或撤销另外通过环境变量/参数传入的 Token。已过期或撤销的
凭据可直接退出后重新登录。也可在网页 User Token 设置页撤销，包括兑换响应丢失时
已签发的 Token。首版没有自动刷新或明文导出功能。

现有命令不强制要求保存登录：无有效凭据时仍可匿名调用；记录过期或不可读会输出警告。`auth status` 直接报告登录问题。Ctrl-C 会取消登录并清理锁；SIGKILL 或断电可能遗留对应实例的 `.lock` 文件，确认没有登录/退出进程运行后再删除。

如果钥匙串条目被删除或元数据损坏，先到网页撤销对应的 OpenLinker CLI Token。确认没有登录/退出进程后，只删除 `openlinker/auth` 中该实例的 JSON 记录（通过 `api` 字段匹配；记录不可读时，文件名为规范化 API URL 的 SHA-256 十六进制值），然后重新登录。钥匙串只是锁定时应先解锁；仅删除本地记录不会撤销远端 Token。

## 配置

未指定 API 参数或环境变量时，CLI 默认连接 `https://openlinker.ai`。
优先级为 **`--api` > `OPENLINKER_API_BASE` > `OPENLINKER_URL` > `https://openlinker.ai`**。
使用本地 Core 时，请显式指定地址：

```bash
export OPENLINKER_API_BASE=http://localhost:8080
export OPENLINKER_USER_TOKEN=ol_user_xxx
```

CLI 不接受已退役的 `OPENLINKER_TOKEN`、`OPENLINKER_RUNTIME_TOKEN`、
`OPENLINKER_DEMO_JWT` 和 `OPENLINKER_API_URL` 别名。也可以通过 `--token`
显式提供 User Token，但日常使用更推荐环境变量，因为命令行参数可能进入 shell history
或暴露在进程列表中。

外围环境可以注入以下标识，用于诊断：

```bash
export OPENLINKER_RUN_ID=33333333-3333-4333-8333-333333333333
export OPENLINKER_AGENT_ID=22222222-2222-4222-8222-222222222222
export OPENLINKER_TRACE_ID=44444444-4444-4444-8444-444444444444
```

这些值只是上下文，不提供 runtime 子调用权限。

## User Token 权限

User Token 的通用管理仍在网页或 API 进行，可在 Core Web 的 `/settings/user-tokens`，或通过
Core 受 JWT 保护的 `/api/v1/user-tokens` API 完成。每枚 Token 只应获得目标命令所需的
Core grant：

| 命令 | 所需 grant |
| --- | --- |
| `context` | 无；该命令不发送 API 请求 |
| `agents search`、`agents get`、`agents card` | `agents:read` |
| `agents shared` | `agents:read`，列出的每个 Agent 都要匹配授权快照 |
| `run` | `agents:run`；等待结果还需 `runs:read` |
| `run --async` | `agents:run` |
| 通过协作授权 `run` 私有 Agent | `agents:run`、`shared-agents:run` 和匹配的授权快照，等待结果还需 `runs:read` |
| `runs get`、`runs children`、`runs events`、`runs messages`、`runs artifacts` | `runs:read` |
| `tasks create` | `tasks:create` |
| `runs cancel` | `runs:cancel` |

`agents:run` grant 可以收窄到单个 Agent。grant 不会跳过 Core 的所有权、可见性或
Run 状态检查。

## 命令

OpenLinker 使用 Cobra/pflag 语法。`--api`、`--agent`、`--input` 等长参数必须使用
双横线；不支持单横线长参数。

```bash
openlinker --api http://localhost:8080 --timeout 60s context
openlinker --api http://localhost:8080 run \
  --agent 22222222-2222-4222-8222-222222222222 \
  --text "hello"
```

查看当前上下文、CLI 版本、surface 版本和 capability；该命令不联网，也不暴露凭据：

```bash
openlinker context
```

发现 Agent：

```bash
openlinker agents search --query "summarization" --callable
openlinker agents get --slug writer-agent
openlinker agents card --slug writer-agent --extended
```

在支持协作的 Core 实例上，列出与当前用户共享的 Agent。

```bash
openlinker agents shared
```

命令请求 `GET /api/v1/collaboration/shared-agents`，输出包含 `items` 数组的 JSON 对象。
每项包含 `id`、`slug`、`name`、`description`、`role`（`caller` 或 `manager`）、
`connection_mode`、`grant_id`、`grant_version` 和 `can_run`。Runtime Agent 还可能
返回 `connection_status`（`offline`、`available`、`full`、`draining` 或
`missing_feature`）。私有 Agent 的 `missing_feature` 表示 Runtime 已在线，但缺少
`collab_callers.v1`。调用时把
Agent 的 `id` 传给 `run --agent`，Core 会再次校验权限。

列表只包含仍然生效且编号、版本均与 User Token 签发快照一致的授权。授权新增或变化后，
需要重新登录或签发新 Token。没有匹配项时返回 `{"items":[]}`。接口隐藏或关闭时可能
返回 404，命令会报错退出。默认登录已包含 `agents:read`。若要通过协作授权运行私有
Agent，请在 `auth login --scopes` 中同时申请 `agents:run` 和 `shared-agents:run`，
并保留仍需使用的其他权限。默认等待结果还需要 `runs:read`，使用 `run --async` 可以直接返回。

把私有任务意图解析为 Skill 和 Agent 推荐：

```bash
openlinker tasks create \
  --query "总结一份长文档" \
  --skill summary
```

启动顶层 Run 并等待结果：

```bash
openlinker run \
  --agent 22222222-2222-4222-8222-222222222222 \
  --input '{"task":"write a short summary"}'
openlinker run --agent writer-agent --text "write a short summary"
```

`--agent` 接受 Agent UUID，或公开、不公开列出（unlisted）Agent 的 slug；slug 会先经
`GET /api/v1/agents/:slug` 查出 ID。私有 Agent 须用 UUID 调用。形如 UUID 的值一律按 ID 使用，并以小写发送。

不加 `--async` 时，`run` 创建 Run 后会持续读取它，直到进入 `success`、`failed`、`timeout`
或 `canceled`。`--timeout` 限制 slug 查询、Run 创建和等待，从读完输入后开始计时。退出码与输出：

| 结果 | stdout | 退出码 |
| --- | --- | --- |
| Run 进入任一终态 | 最终 Run JSON，读取 `.status` 判断结果 | 0 |
| `--timeout` 到期时 Run 仍在执行 | 最后一次读到的 Run JSON | 1 |
| 等待中按 Ctrl-C | 最后一次读到的 Run JSON；Run 继续执行，不会被取消 | 1 |
| Run 创建后读取失败 | 最后一次读到的 Run JSON | 1 |
| Run 未能创建 | 无 | 1 |

创建后的各个退出码 1 情形，错误信息都会给出 Run ID，之后可用
`openlinker runs get --id <run_id>` 查看。等待期间的限流、5xx 和连接中断会重试到
`--timeout` 为止；等待期间不跟随重定向，遇到重定向即结束等待。`workflows run --wait` 的约定不同：工作流未成功即以非零退出。

每个 Run 都会带上 A2A 上下文。不传上下文参数时由 Core 新建对话，`run` 把对话 ID 打印到 stderr：

```text
conversation: ctx-<run_id> (pass --conversation-id ctx-<run_id> to continue it)
```

传 `--conversation-id` 可继续该对话，保留会话的 Agent（例如启用原生隔离的 Agent Node
Agent）能看到之前的轮次。`--protocol-task-id` 设置对话内的任务 ID，`--a2a-context`
接受完整的 A2A 上下文 JSON 对象。参数与 `--a2a-context` 中的值不一致时，在发出任何请求前
直接拒绝。若 Agent 的输入 schema 允许额外字段，Core 还会把上下文 ID 以 `a2a_context_id`、
`a2a_task_id`、`a2a_root_context_id` 写入输入，这与从网站发起的 Run 一致。

长任务可立即返回 Run ID，并提供网络失败后可复用的稳定幂等键：

```bash
openlinker run --async \
  --idempotency-key request-20260721-001 \
  --agent 22222222-2222-4222-8222-222222222222 \
  --input '{"task":"write a detailed report"}'
```

早期 CLI 版本在未传 `--conversation-id`、`--protocol-task-id`、`--a2a-context` 时不发送 A2A
上下文。Core 的幂等校验包含上下文，因此用同一幂等键在新版本中重试这类请求会被
`IDEMPOTENCY_KEY_REUSED` 拒绝。原请求可能已经创建了 Run：请先确认（有 Run ID 时用
`openlinker runs get --id <run_id>`，或查看网站上的运行记录），只有确实要再执行一次时才换用新键。

查看已有 Run 状态和 A2A 轨迹：

```bash
openlinker runs get --id 33333333-3333-4333-8333-333333333333
openlinker runs children --id 33333333-3333-4333-8333-333333333333
openlinker runs events --id 33333333-3333-4333-8333-333333333333
openlinker runs messages --id 33333333-3333-4333-8333-333333333333
openlinker runs artifacts --id 33333333-3333-4333-8333-333333333333
openlinker runs cancel --id 33333333-3333-4333-8333-333333333333
```

`runs children` 调用 `openlinker-go` 的 `ListRunChildren`。CLI 可以查看 child
Run，但不会创建 Agent 子调用。

## Skill 使用说明

Skill 可以通过该 CLI 发现 Agent、启动用户授权的顶层调用，以及查看 Run。只提供带最小
grant 的 `OPENLINKER_USER_TOKEN`。不要把 User Token 放进 prompt 或日志，也不要把
Agent Token 交给 Skill。

原生 SDK handler 通过当前 assignment 的 `RuntimeContext` 调用另一个 Agent，并且必须
提供幂等 key。Provider Runtime session 始终私有；Skill 和调用方命令只使用 Core
conversation ID。

## 项目结构

```text
cmd/openlinker/main.go
pkg/root
pkg/shared
pkg/context
pkg/buildinfo
pkg/run
pkg/tasks/create
pkg/agents/search
pkg/agents/shared
pkg/agents/get
pkg/agents/card
pkg/runs/get
pkg/runs/children
pkg/runs/events
pkg/runs/messages
pkg/runs/artifacts
pkg/runs/cancel
```

## 开发

```bash
GOWORK=off go test ./...
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
GOWORK=off go build ./cmd/openlinker

cd example/agent-skill
GOWORK=off go test ./...
```

`run` 的端到端测试用构建出的二进制调用真实 Core，未设置相应环境变量时自动跳过，结果 JSON
写入 `OPENLINKER_E2E_RESULT`：

```bash
OPENLINKER_E2E_API=https://core.example \
OPENLINKER_CONFIG_DIR=/path/to/saved-login \
OPENLINKER_E2E_DEMO_AGENT=<runtime agent uuid> \
OPENLINKER_E2E_DEMO_SLUG=<same agent's slug> \
OPENLINKER_E2E_NODE_AGENT=<native-isolation agent uuid or slug> \
OPENLINKER_E2E_RESULT=run-e2e.json \
GOWORK=off go test -tags e2e -count=1 -v ./e2e/...
```

可用 `OPENLINKER_USER_TOKEN` 代替 `OPENLINKER_CONFIG_DIR`。可选的 `--input` 值（JSON 或文本）：`OPENLINKER_E2E_DEMO_INPUT`、
`OPENLINKER_E2E_NODE_INPUT`、`OPENLINKER_E2E_NODE_FOLLOWUP`。

完整贡献检查见 [CONTRIBUTING.zh-CN.md](./CONTRIBUTING.zh-CN.md)。安全问题请按照
[SECURITY.zh-CN.md](./SECURITY.zh-CN.md) 提交；可复现 bug 和功能建议见
[SUPPORT.zh-CN.md](./SUPPORT.zh-CN.md)。

## 许可证

Apache-2.0。详见 [LICENSE](./LICENSE)。
