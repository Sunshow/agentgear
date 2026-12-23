# SeedTTS 3.0 网关与 sub2api 计费

SeedTTS 和 SeedAudio 是两套不同的上游协议，不能共用
`/api/v3/contents/generations`：

| 项 | SeedAudio 1.5 | SeedTTS 3.0 |
|---|---|---|
| 上游 | `https://ark.cn-beijing.volces.com/api/v3` | `https://voice.cn-beijing.volces.com/api/v3` |
| 端点 | `POST /contents/generations` | `POST /text-to-speech/{voice_id}/streaming` |
| 认鉴权 | `Authorization: Bearer <Ark Key>` | `X-Api-Key: <豆包语音控制台 API Key>` |
| 响应 | 一次性 JSON，带 `usage.duration_ms` | `text/plain` JSONL 流，无 usage 字段 |
| 计费 | 按输出音频毫秒数，按秒向上取整 | 按输入本文的计费字符数，固定 1 个 token = 1 计费字符 |

官方文档：

- <https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-http-streaming?lang=zh>
- <https://docs.volcengine.com/docs/doubao-voice/billing-instructions?lang=zh>
- <https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-intro?lang=zh>

## 1. 计费字符规则

AgentGear 根据请求体的 `text` 或 `ssml`（二选一）统计字符：

- 汉字（包括日文汉字）每个算 **2** 个字符；
- 英文字母、希腊字母、日文平假名/片假名、标点、特殊符号、空格、换行等
  每个 Unicode 字符算 **1** 个字符；
- SSML 标签按普通字符计费；音频标签（如 `[laughs]`）同样计入。

示例：`你好，world!` = 4 + 5 个字母 + 2 个标点 = **11 个计费字符**。

成功完成（HTTP 2xx，且 JSONL 流中出现 `event=final, is_final=true`）后，
AgentGear 才写计费任务，stub 返回：

```json
{"status":"succeeded","usage":{"completion_tokens":11}}
```

上游非 2xx、流中出现 `error` 事件、连接中断或没有 `final` 事件都不计费。

## 2. AgentGear 配置

`proxy/configs/config.yaml`：

```yaml
gateways:
  - name: volc-seedtts
    path: /volc/voice
    upstream: https://voice.cn-beijing.volces.com/api/v3
    protocol: seedtts
    timeout: 600
    enabled: true
    tts:
      # 豆包语音控制台 API Key（上游 X-Api-Key），不是 Ark Key
      api_key: "你的豆包语音控制台 API Key"
      billing:
        enabled: true
        sub2api_url: "http://sub2api:8080"
        # 留空：按调用方 X-Api-Key / Authorization Bearer 的 sub2api 用户 Key 计费
        api_key: ""
        # 让 sub2api Seedance 账号指向本网关自己的 stub 时才需要；
        # 复用已有 SeedAudio stub 账号时不需要单独配置
        stub_api_key: ""
        model: "seed-tts-3"
        request_timeout_seconds: 10
        retry_interval_seconds: 30
```

UI 中：**Gateways → Add Gateway**，`Protocol Adapter` 填 `seedtts`，填
`Default Upstream URL` 为 `https://voice.cn-beijing.volces.com/api/v3`，然后填写
`SeedTTS Adapter` 区块：

- **Doubao Speech API Key (tts.api_key)**：豆包语音控制台 API Key；
- **Enable sub2api billing (Seedance stub)**；
- **sub2api URL**：`http://sub2api:8080`（AgentGear 服务端可达地址）；
- **Billing model alias**：默认 `seed-tts-3`；
- **Fixed sub2api API Key / Stub API Key**：按需填。

TTS 复用 SeedAudio 的 `audio.store_path`（默认 `./data/audio_tasks.db`）和
`audio.task_ttl_hours`。`tts.api_key` 是必填项；它只发往上游，不会作为计费 Key。

### 2.1 媒体域名 Nginx（可选）

在 `media.example.com` 的 `server` 块增加独立 location：

```nginx
location ^~ /api/v3/text-to-speech/ {
    proxy_pass http://agentgear_media/volc/voice/api/v3/text-to-speech/;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header X-Api-Key $http_x_api_key;
    proxy_buffering off;
    proxy_read_timeout 600s;
    proxy_send_timeout 600s;
}
```

## 3. sub2api 配置与价格

### 3.1 复用已有 Seedance stub 账号

AgentGear 的 `seedtts` 计费 stub 路径为：

```text
<gateway path>/stub/api/v3/contents/generations/tasks
```

例如 `/volc/voice/stub/...`。但 TTS 和 SeedAudio 共用同一个任务库；只要已有
sub2api Seedance 账号指向 SeedAudio 的 `/volc/ark/stub`，**该账号也能读取 TTS 任务**，
不需要新增账号，也不需要修改账号 Base URL。只需：

1. 在该 Seedance 账号的 `model_mapping` 中加入
   `"seed-tts-3": "seed-tts-3"`；
2. 如果启用模型白名单，加入 `seed-tts-3`；
3. 在分组/渠道逐模型定价中为 `seed-tts-3` 添加一张 **Token** 价格卡：
   - 输入价 `0`；
   - 输出价见下；
   - 计费模式不要选按次、图片或视频。

### 3.2 固定费率 ¥1.5 / 万字符 的输出价

stub 的 `completion_tokens` = 本次计费字符数。因此：

```text
sub2api 输出价（$/MTok）
  = 每万字符价格（元）÷ 汇率（元/美元）÷ 10,000 × 1,000,000
  = 每万字符价格（元）÷ 汇率 × 100
```

1 元 = 1 美元时：

| 项目 | 值 |
|---|---:|
| 每万字符挂牌价 | ¥1.5 |
| 1 个计费字符（1 token）的 $ 价 | $0.00015 |
| 分组/渠道输出价（未乘分组倍率） | **150.0000 $/MTok** |

每个分组可以使用不同的倍率 `r`，它作用在模型渠道价之上：

```text
用户实际价（元/万字符）= 1.5 × r
用户实际价（$/MTok）   = 150 × r

如果目标是用户按固定 ¥1.5/万字符结算：
基础输出价（$/MTok）   = 150 ÷ r
```

例如独立分组倍率 `r = 0.90`：

- 渠道/基础输出价填 `150.0000`：最终向用户收 **¥1.35 / 万字符**
  （`1.5 × 0.90`）；
- 如果最终要向用户固定收 **¥1.5 / 万字符**，基础输出价填
  `150 ÷ 0.90 = 166.6667 $/MTok`（`0.000166666667 $/token`）；
- 若分组倍率是 `1.0`，输出价填 `150` 就等于 ¥1.5 / 万字符。

按 token 计价的后台字段值是 `output_price`：150 $/MTok 对应
`0.00015 $/token`；按万字符显示则是 1.5 元。

例如（11 计费字符，基础输出价 150 $/MTok、分组倍率 0.90）：

```text
"你好，world!" → 11 计费字符
cost = 11 ÷ 1,000,000 × 150 × 0.90 = $0.001485
```

### 3.3 客户端请求

客户端仍调用独立媒体域名，`X-Api-Key` 或 `Authorization: Bearer` 放
**sub2api 用户 API Key**（不是豆包语音控制台 Key；后者只配置在 AgentGear 的
`tts.api_key`）：

```bash
curl -N https://media.example.com/api/v3/text-to-speech/{voice_id}/streaming \
  -H 'X-Api-Key: sk-你的sub2api用户Key' \
  -H 'Content-Type: application/json' \
  -d '{
    "text": "你好，欢迎使用语音合成。",
    "model_id": "doubao-seed-tts-3.0",
    "enable_subtitle": false
  }'
```

`model_id` 只能是 `doubao-seed-tts-3.0` 或省略（默认就是该模型）；
`text` 与 `ssml` 二选一。请求体只接受 `application/json`。

## 4. 排障

- AgentGear 日志关键字：
  - `seedtts generation completed`：流成功完成并写计费任务；
  - `seedtts billing settled`：sub2api create/get 结算成功；
  - `seedtts billing settlement failed`：失败重试；
  - `seedtts upstream stream did not complete successfully; billing skipped`：
    上游非成功流，未计费。
- 如果 `X-Api-Key` 填了豆包语音控制台 Key，AgentGear 会把它拿去预检
  sub2api `/v1/usage`，通常会返回 401；客户端必须用 **sub2api 用户 Key**。
- 如果没有收到 billing 记录，检查客户端是否带了绑定音频分组的 sub2api Key、
  `tts.billing.enabled` 是否为 true，以及 `seed-tts-3` 是否加入了对应分组/渠道定价。
