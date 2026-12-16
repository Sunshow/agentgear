# 分流路由与纯透明流转发（Routing & Raw Passthrough）

## 概述

AgentGear 支持将任意网关配置为**纯透明流转发（Raw Passthrough）分流器**，结合标签引擎（Tagging）对客户端请求（如 `User-Agent`、自定义请求头、请求体 `model` 字段）进行识别打标后，按优先级执行：

1. **动态上游分流与认证头覆写**：按标签将请求转发到不同上游地址或替换为不同账号/分组的 API Key（支持 `auto`、`Authorization: Bearer`、`X-Api-Key`、`both`）。
2. **同规则多目标容灾与负载均衡**：支持 `failover`（主备优先级，遇 `429` / `5xx` 或连接失败自动切备号）与 `round_robin`（轮询均摊 + 故障自动切换）。
3. **请求准入拦截**：可针对特定标签直接返回自定义 HTTP 状态码（默认 `403`），也可将网关的 `default_action` 设为 `block` 实现严格的客户端/UA 白名单准入。
4. **内嵌图形配置 WebUI**：启动服务后直接用浏览器访问内部管理端口（默认 `http://127.0.0.1:9001`）即可可视化配置网关、标签规则、分流规则及运行 UA 路由模拟测试。

## 与 Sub2API 联动拓扑

### 拓扑 A：分流至外部第三方 API Key 账号池
- 在 `sub2api` 分组中添加 `API Key` 类型账号，`Base URL` 填写 `http://<agentgear>:9000/router`，开启账号「自动透传」，不覆盖 `User-Agent`。
- 在 AgentGear 中创建路径为 `/router` 的网关，开启 `passthrough: true`。
- 在 `routing.rules` 中按 `$a_claudecode`、`$a_codex` 或自定义 UA 标签配置多个 `targets`（上游地址 + API Key），实现单分组按 UA 分流与 `429` 自动切号。

### 拓扑 B：回环至 Sub2API 内部子分组（支持 OAuth 号池）
- 在 `sub2api` 中建立内部子分组（如 `Pool-ClaudeCode`、`Pool-Codex`）并生成内部系统用户的 API Key。
- AgentGear 网关 `upstream` 指向 `http://<sub2api>:8080`，`passthrough: true`，`default_action: "block"`。
- 分流规则中的 `targets` 留空 `upstream`（自动继承网关的 `sub2api` 地址），仅按 UA 标签覆写对应内部子分组的 `api_key`。

## 配置示例

```yaml
gateways:
  - name: "sub2api-router"
    path: "/router"
    upstream: "http://127.0.0.1:8080"
    passthrough: true
    default_action: "block"          # "fallback" (默认) | "block"
    default_block_status: 403
    default_block_message: "Client User-Agent is not allowed"
    timeout: 300
    enabled: true

routing:
  rules:
    - name: "allow_codex_cli"
      priority: 10
      enabled: true
      gateways: ["sub2api-router"]
      tags: ["$a_codex"]
      action: "route"
      strategy: "round_robin"        # "failover" | "round_robin"
      targets:
        - name: "codex-pool-1"
          upstream: ""               # 留空则继承网关 upstream
          api_key: "sk-sub2api-codex-pool-1"
          auth_header: "authorization"
        - name: "codex-pool-2"
          upstream: ""
          api_key: "sk-sub2api-codex-pool-2"
          auth_header: "authorization"

    - name: "allow_claude_code"
      priority: 20
      enabled: true
      gateways: ["sub2api-router"]
      tags: ["$a_claudecode"]
      action: "route"
      targets:
        - name: "claude-pool"
          api_key: "sk-sub2api-claude-pool"
          auth_header: "auto"
```

## 管理 API

| 方法与路径 | 说明 |
|-----------|------|
| `GET /api/routing/rules` | 获取所有分流路由规则 |
| `POST /api/routing/rules` | 创建分流路由规则（实时生效并写入配置） |
| `PUT /api/routing/rules/:name` | 更新分流路由规则（实时生效并写入配置） |
| `DELETE /api/routing/rules/:name` | 删除分流路由规则 |
| `POST /api/routing/test` | 模拟请求 Header/UA，预览命中的标签与分流目标（自动脱敏密钥） |

## WebUI 与管理 API 安全认证

在 `config.yaml` 中配置 `server.auth`（或设置环境变量 `AGENTGEAR_SERVER_AUTH_PASSWORD` / `AGENTGEAR_SERVER_AUTH_TOKEN`）即可自动开启端口 `9001` 的鉴权保护：

```yaml
server:
  api_port: 9001
  auth:
    username: "admin"
    password: "your-strong-password"
    token: ""                 # 可选静态 API Token
    session_ttl_hours: 168
```

- 开启后除静态前端页面、`/api/health`、`/api/auth/status`、`/api/auth/login` 外，所有 `/api/*` 与 WebSocket `/api/ws` 均要求认证。
- 支持 **用户名+密码登录**（签发 `HttpOnly` 会话 Cookie + Bearer 会话 Token，内置单 IP 登录防爆破限流）及 **静态 API Token** 访问，也可在 WebUI 左下角 **Settings → Security & Auth** 中在线修改密码并持久化到配置文件。

