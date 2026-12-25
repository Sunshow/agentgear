---
name: integration-doc
description: Write or update public API/integration documentation (especially docs/integration) with placeholder-only examples. Use when adding or changing a gateway, protocol, billing guide, multipart example, or any caller-facing integration doc so no real deployment, account, credential, or customer data leaks.
---

# AgentGear 对接文档编写

`docs/integration/` 是公开文档，只描述可公开的协议、配置写法和计费公式。
示例一律用占位符或合成数据，不得复制联调环境、真实请求、真实响应或运维配置。

## 绝不能写入文档

- 真实公网/内网域名、节点或机房代号、集群/实例/容器/upstream 名称、IP、端口
- 真实 API Key、Bearer/Authorization 值、密码、Cookie、签名、私有 Key（测试 Key 也算）
- 真实 UUID、请求/任务/会话/日志/账号 ID、group/channel/pricing/usage log ID
- 真实 S3 bucket、endpoint、对象 key、预签名 URL、上传后的音频 URL
- 真实用户数据、真实转写文本、真实账单金额或 usage log 明细、真实时间戳
- 从终端、抓包、Nginx、数据库、日志或控制台直接粘贴的输出
- 仅用于现有部署的私有路径、Nginx upstream、机器名、代理拓扑或其他内部信息

不要因为“只是示例”就填一个真实存在的主机名、Key、UUID 或对象路径；这类值必须
改成占位符或明确的合成值。

## 可以写入文档

- 官方公开的 API 地址、协议路径、资源 ID、模型名、状态码、错误码和公开价格
- 官方公开文档的链接
- 代码实现的约束、限制、扩展字段和行为说明
- 以下占位符，以及保留示例域名（如 `example.com`）下的虚构路径

### 推荐占位符

| 含义 | 占位符 |
|---|---|
| 对外媒体入口 | `<AgentGear>` |
| 网关名称 / 挂载前缀 | `<GATEWAY_NAME>` / `<GATEWAY_PREFIX>` |
| AgentGear 内网反向代理地址 | `<AGENTGEAR_INTERNAL_ADDR>` |
| 内部 sub2api 地址 | `<SUB2API_URL>` |
| sub2api 用户 Key | `<SUB2API_API_KEY>` |
| 上游语音 Key / Ark Key | `<DOUBAO_SPEECH_API_KEY>` / `<ARK_API_KEY>` |
| 请求 ID / 完成 ID / 日志 ID | `<REQUEST_ID>` / `<CHAT_COMPLETION_ID>` / `<LOG_ID>` |
| 上游任务 ID / 账号 ID | `<UPSTREAM_TASK_ID>` / `<ACCOUNT_ID>` |
| 计费别名、分组名 | `<BILLING_MODEL_ALIAS>` / `<GROUP_NAME>` |
| S3 信息 | `<S3_BUCKET>` / `<S3_ENDPOINT>` / `<S3_PREFIX>` |

若字段必须展示格式（例如 UUID），仍用占位符并说明格式，不要用可能让人误以为是
真实值的随机字符串。示例文件名用 `speech.wav`、`meeting.mp3` 等通用名称。

## 编写流程

1. 先读实现代码和现有文档，确认接口路径、字段、默认值、错误码和计费条件。
2. 文档开头用一段话说明用途和适用场景，并与相近协议区分，避免调用方混用。
3. 用表格列出请求路径、鉴权方式、Content-Type、协议和大小/时长限制。
4. 请求示例使用占位符：`<AgentGear>`、`<SUB2API_API_KEY>`、`<REQUEST_ID>`。
5. 响应示例只展示字段名和明显合成/占位的值，不粘贴真实输出。
6. 单独说明扩展行为、错误处理、计费触发点、重试/去重语义和权限边界。
7. 配置和 Nginx 示例把所有真实地址、Key 和名称换成占位符，并在开头说明
   `<...>` 需要替换。
8. 新文档放入 `docs/integration/`，并在 `AGENTS.md` 的文档索引登记；相关旧文档
   加交叉链接。
9. 只更新文档，不自动 `git commit` 或 `git push`，除非用户明确要求。

## 发布前检查

- 查看 `git diff -- docs/integration AGENTS.md` 和新增文件，确认没有真实信息。
- 搜索新增内容中的 `http://`、`https://`、`Bearer `、`sk-`、长十六进制串、
  UUID、数字 ID、真实域名和内网主机名；只允许官方公开地址、占位符和
  `example.com` 等保留示例域名。
- 确认解释字段时没有引入真实示例或把之前的真实联调结果写进来。
- 确认文档例子和当前实现一致（字段名、路径、状态码、扩展字段）。
- 如修改了可执行的配置示例，验证 YAML/JSON 可解析（占位符可作为字符串）。
- 不包含真实凭据联调记录；需要验证结果时，用文字描述行为，不贴敏感输出。

## 常见错误

- 用实际响应里的 `id`、`request_id`、`logid` 或文本作为示例。
- 为了“更清楚”展示真实域名、内网主机或 Nginx upstream。
- 把测试 Key、测试 UUID、测试 bucket 当成示例。
- 在文档里写某次真实消费的 token 数、账单金额或账户 ID。
- 新增协议文档却忘记更新 `AGENTS.md` 索引和旧文档交叉链接。
- 更新文档时顺带自动提交。
