# SeedASR 2.0 一句话识别调用文档

SeedASR 把豆包语音一句话识别封装为 OpenAI 兼容的 Chat Completions 接口。
调用方只发普通 HTTP 请求，不需要自己处理 WebSocket。

需要直接上传音频文件（`multipart/form-data`）、做长音频转写或使用原生
异步 `submit/query` 协议时，使用 [SeedASR AUC 录音文件识别](seedasr-auc.md)。
本文的 chat completions 接口只支持 `input_audio` 和 `audio_url` 两种输入。

## 基本信息

| 项目 | 值 |
|---|---|
| 接口 | `POST https://<AgentGear>/v1/chat/completions` |
| 鉴权 | `Authorization: Bearer <SUB2API_API_KEY>`；也接受 `X-Api-Key: <SUB2API_API_KEY>` |
| 模型 | `doubao-seed-asr-2.0` |
| Content-Type | `application/json` |
| 单次请求体上限 | 128 MB |
| 单次请求超时 | 最多 600 秒 |

API Key 是 sub2api 的用户 Key（不是火山 Speech Key）。可用模型名为
`doubao-seed-asr-2.0`；网关不校验模型名，只把它回显到响应和日志。

下面示例中的 `<AgentGear>` 是媒体入口占位符，调用时替换为实际域名。

音频格式支持 `wav`、`mp3`、`ogg`、`pcm`。推荐使用 16kHz、16bit、单声道的
PCM/WAV。接口只做转写，文本 content part 只作为上下文占位，不参与识别。

## 方式一：标准 `input_audio`（base64）

适用于直接把音频文件内容放进请求体的场景。`data` 传纯 base64，或
`data:audio/wav;base64,...` 形式的 data URL；`format` 可传
`wav` / `mp3` / `ogg` / `pcm`，省略时从文件头或 data URL 推断。

```bash
curl -sS https://<AgentGear>/v1/chat/completions \
  -H 'Authorization: Bearer <SUB2API_API_KEY>' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "doubao-seed-asr-2.0",
    "messages": [{
      "role": "user",
      "content": [{
        "type": "input_audio",
        "input_audio": {
          "data": "<音频文件的 base64>",
          "format": "wav"
        }
      }]
    }]
  }'
```

Python（OpenAI SDK）：

```python
import base64
from openai import OpenAI

with open("speech.wav", "rb") as f:
    audio_b64 = base64.b64encode(f.read()).decode()

client = OpenAI(
    api_key="<SUB2API_API_KEY>",
    base_url="https://<AgentGear>/v1",
)
resp = client.chat.completions.create(
    model="doubao-seed-asr-2.0",
    messages=[{
        "role": "user",
        "content": [{
            "type": "input_audio",
            "input_audio": {"data": audio_b64, "format": "wav"},
        }],
    }],
)
print(resp.choices[0].message.content)
```

## 方式二：`audio_url`

适用于音频已经在公网可访问的场景。AgentGear 的服务器会直接下载 URL；
该 URL 必须能被 AgentGear 服务器访问，无需额外鉴权，且只能是 `http`/`https`。

Content part 形式：

```json
{
  "model": "doubao-seed-asr-2.0",
  "messages": [{
    "role": "user",
    "content": [{
      "type": "audio_url",
      "audio_url": {"url": "https://example.com/speech.wav", "format": "wav"}
    }]
  }]
}
```

`format` 可选；省略时依次从 URL 扩展名、响应 `Content-Type`、音频字节推断。
还有以下等价简写：

```json
{"type": "audio_url", "audio_url": "https://example.com/speech.wav"}
```

```json
{
  "model": "doubao-seed-asr-2.0",
  "audio_url": "https://example.com/speech.wav",
  "messages": [{"role": "user", "content": "转写这段音频"}]
}
```

也可把 URL 放到 `input_audio.url`（或 `input_audio.audio_url`）。一次请求
**只能提供一个音频输入**；同时给多个 content part 或同时给顶层
`audio_url` 会返回错误。URL 下载不支持自定义请求头，建议直接使用音频文件的长期可访问链接。

## 语言

可选顶层字段 `"language": "zh-CN"`（也支持 `en-US`、`ja-JP` 等官方值）。
不传则由模型自动支持中文、英文及多种方言/小语种。该字段会透传给上游
`audio.language`。

## 响应（非流式）

```json
{
  "id": "<CHAT_COMPLETION_ID>",
  "object": "chat.completion",
  "created": 1700000000,
  "model": "doubao-seed-asr-2.0",
  "choices": [{
    "index": 0,
    "message": {"role": "assistant", "content": "示例转写文本。"},
    "logprobs": null,
    "finish_reason": "stop"
  }],
  "usage": {
    "prompt_tokens": 0,
    "completion_tokens": 12345,
    "total_tokens": 12345
  }
}
```

**注意 `usage.completion_tokens` 是音频时长（毫秒），不是文本 token 数**；
`prompt_tokens` 恒为 0，`total_tokens == completion_tokens`。
例如 12.345 秒音频会返回 `completion_tokens = 12345`。这个值用于 sub2api
按时长计费，不要用它估算文本 token。

## 流式 `stream: true`

设置 `"stream": true` 后返回 `text/event-stream`。因为一句话识别是在整段
音频结束后才给出结果，网关不会伪造逐字增量，只在结束时发送完整文本：

1. 第一块 `chat.completion.chunk`：`delta.role = "assistant"`，
   `delta.content` 为完整转写文本；
2. 第二块：`delta = {}`，`finish_reason = "stop"`；
3. 如果设置 `"stream_options": {"include_usage": true}`，再发一块
   `choices: []`、带 `usage` 的 chunk；
4. 最后是 `data: [DONE]`。

```json
{
  "model": "doubao-seed-asr-2.0",
  "stream": true,
  "stream_options": {"include_usage": true},
  "messages": [{
    "role": "user",
    "content": [{
      "type": "input_audio",
      "input_audio": {"data": "<base64>", "format": "wav"}
    }]
  }]
}
```

非 `stream` 的响应是一次 JSON，不带 `data: [DONE]`。

## 错误

错误为 OpenAI 风格：

```json
{"error": {"message": "an input_audio or audio_url audio input is required",
           "type": "invalid_request_error", "param": null, "code": "invalid_request"}}
```

常见状态和 `code`：

| HTTP | code | 情况 |
|---|---|---|
| 400 | `invalid_request` | 缺 model、缺音频、多个音频输入、JSON/表单错误等 |
| 400 | `invalid_audio` | 音频格式不支持、base64 无效、URL 下载失败或超限 |
| 401 | `unauthorized` | 未带 API Key |
| 401 | `authentication_error` | sub2api 拒绝了 API Key |
| 413 | `request_too_large` | 请求体超过 128 MB |
| 415 | `unsupported_media_type` | `Content-Type` 不是 JSON |
| 502 | `asr_upstream_error` | 火山识别服务失败 |
| 502 | `billing_unavailable` | sub2api 鉴权/计费前置校验失败 |

上游错误只在 HTTP 返回通用 `asr_upstream_error`，不会暴露火山 Key 或内部
错误详情；需要排障时拿请求时间让运维查 AgentGear 的
`seedasr recognition failed` 日志。

## 常见限制

- 本接口只接受上面这 2 种音频输入方式，不支持 `messages[].content` 的
  multipart / 文件上传；文件上传请使用 [SeedASR AUC](seedasr-auc.md)。
- `audio_url` 的下载由服务端完成，填写 AgentGear 服务器可访问的地址；建议音频 < 128 MB。
- 一次只转写一段音频；多段音频分多次请求。
- 一次请求只做「转写」，不会按文本 content 的指令生成答案。
- 流式响应虽用 `text/event-stream`，文本仍只在结束时一次返回。
