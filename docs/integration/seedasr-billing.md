# SeedASR 2.0 一句话识别网关与 sub2api 计费

AgentGear 的 `seedasr` 适配器把豆包语音的**一句话识别**封装成
OpenAI 兼容的 `chat/completions` 接口，并通过 sub2api 的 Seedance
计费 stub 按音频时长结算。

面向调用方的接口说明和示例见 [seedasr-api.md](seedasr-api.md)。

两个公开入口 `https://media.wududu.com`（sg02）与
`https://media.gptsos.net`（sg10）均已部署，模型名同为 `doubao-seed-asr-2.0`。

## 1. 选型：旧的 FastASR 不要再用

截至 2026-12-23：

| 用途 | 资源 ID | 状态 |
|---|---|---|
| 录音文件识别极速版 | `volc.bigasr.auc_turbo` | 已从豆包语音控制台下线，仅存量用户可继续用 |
| 录音文件识别标准版 2.0 | `volc.seedasr.auc` | 可用，submit → query，按小时计费 |
| 一句话识别 2.0 小时版 | `volc.seedasr.sauc.duration` | **推荐，本适配器默认值**，按小时计费 |
| 一句话识别 2.0 并发版 | `volc.seedasr.sauc.concurrent` | 可用，需购买并发包，定价口径与小时版不同 |
| 豆包流式语音识别模型 1.0 | `volc.bigasr.sauc.duration` | 历史版本；2.0 未开通时曾临时使用，2026-12-23 22:56 已切回 2.0 |

> 实测记录（2026-12-23）：sg02 该 Speech Key 最初未开通 2.0，返回
> `403 resource_id requested resource not granted`，于是临时使用 1.0 的
> `volc.bigasr.sauc.duration`。后在控制台开通 2.0，等待约 20s 后
> `volc.seedasr.sauc.duration` 实测 3.129s WAV 返回正确文本；
> 当前部署 `asr.resource_id=volc.seedasr.sauc.duration`，sub2api 分组
> `doubao-seed-asr-2.0`、计费别名 `seed-asr-2`、倍率 1x。

这里选择引用文档里的**豆包流式语音识别模型 2.0 一句话识别**（方舟模型名
`doubao-seed-asr-2.0`，资源 `volc.seedasr.sauc.duration`）。
它的输入是流式音频 WebSocket，一句话说完后返回稳定的整句结果；相比
1.0 和已下线的录音文件极速版，是当前可直接新开通的“快速出结果”
等价入口。`volc.seedasr.sauc.concurrent` 只是同一模型按并发资源计费，
不是另一个模型。

同一套一句话识别协议有两个入口，区别是 Key 的归属：

| 入口 | WSS 地址 | X-Api-Key |
|---|---|---|
| 豆包语音控制台标准入口（本适配器默认） | `wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream` | 豆包语音控制台 API Key（UUID 形态） |
| 方舟 Agent Plan 语音模型（可选） | `wss://openspeech.bytedance.com/api/v3/plan/sauc/bigmodel_nostream` | Agent Plan 专属 API Key（`ark-...`） |

两者的 `X-Api-Resource-Id` 都是 `volc.seedasr.sauc.duration`，二进制协议相同；
**不要拿普通方舟模型 Key 去连语音入口**（会 401）。标准入口用豆包语音
控制台 API Key；Agent Plan 入口必须用 Agent Plan 订阅下的 `agent-plan`
专属 Key/席位 Key，普通 `ark-...` 模型 Key 即使能调 `/api/v3/models` 也
不等于有语音权益。本适配器默认连标准入口，`upstream` 可切换。

官方参考：

- <https://docs.volcengine.com/docs/doubao-voice/unidirectional-streaming-automatic-speech-recognition-websocket?lang=zh>
- <https://docs.volcengine.com/docs/doubao-voice/access-must-read-1-1?lang=zh>
- <https://ark.volcengine.com/region:cn-beijing/docs/agent-plan-personal-voice-model>（方舟 Agent Plan 语音模型／ASR Streaming）
- <https://docs.volcengine.com/docs/doubao-voice/billing-instructions?lang=zh>

## 2. 客户端协议：OpenAI chat completions

网关的 HTTP 入口（默认挂载 `/volc/asr`）：

```text
POST <gateway-path>/v1/chat/completions
Authorization: Bearer <sub2api 用户 Key>
Content-Type: application/json
```

`model` 只作为 OpenAI 模型名回传和日志标识；真正发给上游的
`request.model_name` 固定为 `bigmodel`，资源版本由 `asr.resource_id`
决定。例如客户端可以统一使用 `doubao-seed-asr-2.0`。

### 2.1 标准 `input_audio`（base64）

OpenAI 标准 content part，音频需放在 `messages[].content` 数组中：

```bash
curl https://media.wududu.com/v1/chat/completions \
  -H 'Authorization: Bearer sk-你的sub2api用户Key' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "doubao-seed-asr-2.0",
    "messages": [{
      "role": "user",
      "content": [
        {"type": "text", "text": "请逐字转写这段音频"},
        {"type": "input_audio", "input_audio": {"data": "<base64>", "format": "wav"}}
      ]
    }]
  }'
```

`input_audio.format` 支持 `wav`、`mp3`、`ogg`、`pcm`。也兼容
`input_audio.data` 直接放 `data:audio/wav;base64,...` 的 data URL。
文本 content part 只作为上下文占位；当前模型没有文本指令能力，
不会改动转写结果。

### 2.2 新增 `audio_url`（URL 输入）

为方便调用方直接传录音链接，扩展了两种写法：

```json
{
  "model": "doubao-seed-asr-2.0",
  "messages": [{
    "role": "user",
    "content": [
      {"type": "audio_url", "audio_url": {"url": "https://example.com/voice.wav"}}
    ]
  }]
}
```

- `{"type":"audio_url","audio_url":{"url":"https://...","format":"wav"}}`：
  `format` 可省略，会依次从 URL 扩展名、响应 `Content-Type`、音频头部推断。
- 兼容 `{"type":"audio_url","audio_url":"https://..."}` 字符串形式，以及
  `{"type":"input_audio","input_audio":{"url":"https://..."}}`。
- 顶层快捷字段 `"audio_url": "https://..."` 也支持（与 content part 二选一）。
- URL 必须可由 AgentGear 所在机器直接访问，支持 HTTP/HTTPS 和
  `data:audio/...;base64,...` data URL；不支持需要鉴权的链接。
- 因为上游一句话识别协议只收音频流、不接收 URL，AgentGear 会先下载音频
  （受 `audio.max_request_mb` 限制），再切包送上游。远程下载失败或格式
  无法判断时返回 400/502 的 OpenAI 风格错误，不产生计费任务。

只允许一个音频输入；同时给多个 content part 或同时给 content 和顶层
`audio_url` 会返回 `exactly one audio input is supported`。

### 2.3 响应

非流式返回标准 `chat.completion`，转写文本在
`choices[0].message.content`：

```json
{
  "id": "chatcmpl-...",
  "object": "chat.completion",
  "created": 1797978700,
  "model": "doubao-seed-asr-2.0",
  "choices": [{
    "index": 0,
    "message": {"role": "assistant", "content": "您好，我是您的 AI 助手。"},
    "logprobs": null,
    "finish_reason": "stop"
  }],
  "usage": {"prompt_tokens": 0, "completion_tokens": 8040, "total_tokens": 8040}
}
```

`stream: true` 会返回 `text/event-stream`（`chat.completion.chunk` +
`data: [DONE]`）。因为上游一句话识别在整段音频结束时才给稳定结果，
流式响应也只在结束时发送一个完整文本 chunk，不伪造逐字增量。
`stream_options.include_usage: true` 时最后再发送只带 `usage` 的 chunk。

**`completion_tokens` 不是文本 token 数**：它是豆包响应
`payload_msg.audio_info.duration`（毫秒），与 SeedAudio / SeedTTS 一样
通过 `completion_tokens` 承载计费量。`prompt_tokens` 恒为 0。
如果客户端对 usage 做文本 token 统计，请忽略 ASR 的这两个字段。

## 3. AgentGear 配置

```yaml
gateways:
  - name: volc-seedasr
    path: /volc/asr
    upstream: wss://openspeech.bytedance.com/api/v3/sauc/bigmodel_nostream
    protocol: seedasr
    timeout: 600
    enabled: true
    asr:
      # 豆包语音控制台签发的 API Key，发到上游 X-Api-Key。
      # 若改走方舟 Agent Plan 入口，则换成其 agent-plan 专属 Key 和 /plan/ 端点。
      api_key: "your-doubao-speech-console-api-key"
      # 默认 volc.seedasr.sauc.duration；并发版改 volc.seedasr.sauc.concurrent
      resource_id: volc.seedasr.sauc.duration
      billing:
        enabled: true
        sub2api_url: http://sub2api:8080
        api_key: ""       # 空：按调用方 Key 计费；也可填固定 sub2api Key
        stub_api_key: ""
        model: seed-asr-2
        request_timeout_seconds: 10
        retry_interval_seconds: 30
```

`upstream` 可以填以上完整 WSS 端点，也可填 API 基础地址：
- `https://openspeech.bytedance.com/api/v3` 或只填域名 → 补 `/api/v3/sauc/bigmodel_nostream`（标准 Speech 入口，默认）
- `https://openspeech.bytedance.com/api/v3/plan` → 补 `/sauc/bigmodel_nostream`（Agent Plan 入口）

AgentGear 会把 http/https 转成 ws/wss。若经过支持同等协议的转售商，把
端点换成其 WSS 地址和对应 Key 即可。

启动日志应有：

```text
SeedASR gateway 'volc-seedasr' registered: /volc/asr/* protocol=seedasr -> wss://... (billing=true)
```

## 4. 媒体域名 Nginx

在同域 Nginx 的 `server` 块（参考 `media.wududu.com` / `media.gptsos.net`）添加：

```nginx
location = /v1/chat/completions {
    proxy_pass http://agentgear_media/volc/asr/v1/chat/completions;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header X-Api-Key $http_x_api_key;
    proxy_set_header Content-Type $content_type;
    proxy_buffering off;          # SSE 必须
    proxy_request_buffering off;  # 大 base64 JSON 可选
    proxy_read_timeout 600s;
    proxy_send_timeout 600s;
    proxy_connect_timeout 30s;
}
```

也可以不给公开媒体域名加 route，而把 AgentGear 的 chat 接口注册成
sub2api 的 OpenAI 兼容上游。此时**关闭**该 gateway 的 `asr.billing`
（`enabled: false` 或不写 `billing`），让 sub2api 按正常 chat usage 计费；
原因见下一节。

## 5. sub2api 计费

### 5.1 方式 A（默认，同 SeedAudio / SeedTTS）：AgentGear 直接收 Key 并走 stub

1. 在 sub2api 建一个分组（比如 `doubao-seed-asr-2.0`，倍率自定；1 元=1 美元
   口径下如需 1x 就填 1.0），给用户 Key。
2. 给能调度该分组的 Seedance 计费 stub 账号（可复用现有
   `volc-seedaudio-billing-stub` / `volc-seedtts-billing-stub`）的
   `model_mapping` 加一行：`seed-asr-2: seed-asr-2`；分组白名单也加
   `seed-asr-2`。
3. 在对应 channel 的逐模型定价加一张 **Token** 价格卡：
   - `models`: `seed-asr-2`
   - `billing_mode`: `token`
   - `input_price`: `0`
   - `output_price`: 见下方公式
   - 平台 `openai`
4. 用户调用 `https://<媒体域名>/v1/chat/completions`，带 sub2api 用户 Key；
   AgentGear 用 `/v1/usage` 校验 Key → 调上游 → 成功后创建一条
   `asr_...` 的 stub task，并 GET 让 sub2api 记 usage。

stub 返回 `completion_tokens = audio_info.duration`（毫秒），所以：

```text
基础输出价（$/MTok） = 每小时原价（元） ÷ 汇率（元/美元） ÷ 3.6
1 元=1 美元、¥1/小时：1 ÷ 3.6 = 0.2777777778 $/MTok
每 token 输出价：0.0000002777777778
```

验证示例：8.04 秒音频 → `completion_tokens=8040` →
`8040 × 0.0000002777777778 = 0.0022333333` 美元（乘分组倍率前）。
`volc.seedasr.sauc.duration` 后付费官方价 ¥1/小时；资源包折扣按实际合同
换算即可。`volc.seedasr.sauc.concurrent` 是预付并发包，不能直接套用
¥1/小时，若使用该资源应另配价格或倍率（例如并发包成本已预付时设 0）。

sg02 当前价格卡（group 91 / channel 8，pricing id 1562）使用 2.0 单价
`0.000000277778 $/token`；6.36 秒音频产生 `completion_tokens=6360`、
`actual_cost=0.0017666681`（usage_logs id 7871026）。

**如果回退到 1.0 小时版** `volc.bigasr.sauc.duration`，官方后付费价是
¥4.5/小时：`4.5 ÷ 3.6 = 1.25 $/MTok`，即 `0.00000125 $/token`，输入 0，
需同步改价格卡。

AgentGear 只有在收到上游最终包（`is_last_package` 且成功）并且
`audio_info.duration > 0` 时才写计费任务；上游错误、断流、客户端取消不
计费。任务写入共享 `audio.store_path`，`GatewayPrefix` 和 `Tier=asr`
把它与 SeedAudio/TTS 的 pending 重试隔离开。若结算失败，后台按
`asr.billing.retry_interval_seconds` 重试；同一 task id 在 sub2api 幂等。

### 5.2 方式 B：把 AgentGear 当 sub2api 的 OpenAI 上游（可选）

`seedasr` 的 chat 响应已经带 `usage`，所以也可以用 sub2api 的普通 OpenAI
上游通道转发：

- AgentGear gateway：`asr.billing` **不启用**；
- sub2api 上游账号 base URL 指向媒体域名的 OpenAI 接口（或直接
  `http://agentgear:9000/volc/asr/v1`），以及一个 http 客户端可达 host；
- 分组/渠道模型价格按 `completion_tokens = 毫秒` 同样配置。

此时不要在 AgentGear 再开 billing，否则会双重扣费。方式 A 的优点是不用
改 sub2api 的 OpenAI 上游路由，和现有 SeedAudio / SeedTTS 计费模型完全
一致，因此作为默认方案。

## 6. 排障

AgentGear 日志关键词：

- `seedasr recognition completed`：上游成功；看 `log_id`、`duration_ms`。
- `seedasr billing settled` / `seedasr billing settlement failed`：计费。
- `seedasr recognition failed`：上游 WebSocket 或鉴权失败；确认
  `asr.api_key` 与 `upstream` 入口匹配（Agent Plan 的 `ark-...` Key 只能走
  `/api/v3/plan/sauc/bigmodel_nostream`，Speech 控制台 Key 走
  `/api/v3/sauc/bigmodel_nostream`），且已开通
  `volc.seedasr.sauc.duration`（2.0 小时版）或 Agent Plan 语音模型权益。
- 常见 401：调用方带的是上游语音 Key 而不是 sub2api 用户 Key（或 Key 与
  `upstream` 入口不匹配）。
- 常见 400：`audio format is required` / `unsupported audio format`（只支持
  wav、mp3、ogg、pcm）；或 `audio_url` 下载不到；或 content part 不是
  `input_audio` / `audio_url`。
- 测试要先确认上游该资源已开通。旧的 `volc.bigasr.auc_turbo` 已经对新用户
  下线，报 404/未开通时不要再用旧资源。sg02 已在 2026-12-23 22:56 开通
  2.0 并切到 `volc.seedasr.sauc.duration`；若回退 1.0，需同时改
  `resource_id` 和 sub2api 价格卡。
