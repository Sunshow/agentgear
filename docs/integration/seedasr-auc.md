# SeedASR AUC：豆包录音文件识别 2.0 标准版

`protocol: seedasrauc` 把火山 `volc.seedasr.auc`（豆包录音文件识别模型 2.0
标准版）原样转发到 AgentGear，不再封装为 chat completions。它走官方的
异步 `submit → query` 协议，适合会议录音、访谈、播客等最长 5 小时的长音频。

| 项目 | 值 |
|---|---|
| 提交 | `POST https://<AgentGear>/api/v3/auc/bigmodel/submit` |
| 查询 | `POST https://<AgentGear>/api/v3/auc/bigmodel/query` |
| 资源 ID | `volc.seedasr.auc` |
| 音频 | 最长 5 小时，文件最大 512MB；wav/mp3/ogg/spx/amr/aac/m4a |
| 返回 | 通常 3 小时内；短音频很快 |
| 后付费 | 0.8 元/小时 |

文档中的 `<...>` 均为占位符，示例域名只使用保留域名 `example.com`，调用时
替换为实际值。接口鉴权沿用 sub2api 用户 Key：
`Authorization: Bearer <SUB2API_API_KEY>` 或 `X-Api-Key: <SUB2API_API_KEY>`。

## 1. 提交任务

```bash
curl -sS -D - https://<AgentGear>/api/v3/auc/bigmodel/submit \
  -H 'Authorization: Bearer <SUB2API_API_KEY>' \
  -H 'X-Api-Request-Id: <REQUEST_ID>' \
  -H 'Content-Type: application/json' \
  -d '{
    "audio": {
      "url": "https://example.com/meeting.mp3",
      "format": "mp3",
      "language": "zh-CN"
    },
    "request": {
      "model_name": "bigmodel",
      "enable_itn": true,
      "enable_punc": true,
      "enable_ddc": true,
      "show_utterances": true
    }
  }'
```

- `X-Api-Request-Id` 是任务 ID，提交和查询必须用同一个 UUID；提交时省略则
  AgentGear 会生成一个，并通过响应头 `X-Api-Request-Id` 返回。
- 提交成功以响应头 `X-Api-Status-Code: 20000000` 为准；HTTP 200 不等于成功。
- 成功响应体通常为空；`X-Api-Message`、`X-Tt-Logid` 也会原样返回。
- 请求字段、热词、上下文、说话人分离等全部按火山官方 AUC 文档，不经过
  OpenAI 字段转换。

## 2. 查询任务

```bash
curl -sS -D - https://<AgentGear>/api/v3/auc/bigmodel/query \
  -H 'Authorization: Bearer <SUB2API_API_KEY>' \
  -H 'X-Api-Request-Id: <REQUEST_ID>' \
  -H 'Content-Type: application/json' \
  -d '{}'
```

`X-Api-Status-Code` 常见值：

| 值 | 含义 |
|---|---|
| `20000000` | 成功，响应体有 `audio_info.duration` 和 `result.text` |
| `20000001` | 正在处理中，继续轮询 |
| `20000002` | 排队中，继续轮询 |
| `20000003` | 静音音频 |
| `45000001` | 请求参数无效 |
| `45000002` | 空音频 |
| `45000132` | 音频超过大小限制 |
| `45000151` | 音频格式不正确 |

成功后响应体例如：

```json
{
  "audio_info": {"duration": 12345},
  "result": {
    "text": "完整转写文本",
    "utterances": [
      {
        "text": "分句文本",
        "start_time": 0,
        "end_time": 1000,
        "words": [{"text": "字", "start_time": 0, "end_time": 100}],
        "additions": {"speaker": "1"}
      }
    ]
  }
}
```

AgentGear 原样返回上游的 HTTP 状态、响应体、`X-Api-Status-Code`、
`X-Api-Message`、`X-Tt-Logid` 和 `X-Api-Request-Id`。轮询间隔、超时和重试由
客户端控制，建议 1–3 秒起步并退避。

## 3. base64 扩展（AgentGear 转存 S3）

火山上游只接受 `audio.url`。AgentGear 额外支持把音频字节放在 `audio.data`：

```json
{
  "audio": {"data": "<base64 或 data:audio/wav;base64,...>", "format": "wav"},
  "request": {"model_name": "bigmodel"}
}
```

- `audio.data` 与 `audio.url` 互斥。
- 也可直接把 `audio.url` 填成 `data:audio/...;base64,...`；AgentGear 会识别并转存。
- 收到 base64 后，AgentGear 解码、校验格式、上传 S3，再把提交体里的
  `audio.data` 删掉并替换成 `audio.url`（返回的公共/预签名 URL）与
  `audio.format`，然后才调用火山。上游不会看到 base64。
- 需要 `s3.enabled` 且 S3 凭据完整；对象 key 形如
  `<s3.prefix>/asr/YYYY/MM/DD/<sha256>.<ext>`。未配置 S3 时返回 400
  `invalid_audio`。
- 大小受 `audio.max_request_mb` 限制；base64 和上传后的数据都不能超过它。
- 数据 URL 的 media type 或 `audio.format` 用于确定格式，省略时可从 WAV/MP3/
  OGG/AMR/M4A/AAC 文件头推断。`spx` 建议显式传 `audio.format`。

### 3.1 multipart 文件上传

同一个 submit 路径也接受 `multipart/form-data`，用户可以直接上传音频文件：

```bash
curl -sS -D - https://<AgentGear>/api/v3/auc/bigmodel/submit \
  -H 'Authorization: Bearer <SUB2API_API_KEY>' \
  -H 'X-Api-Request-Id: <REQUEST_ID>' \
  -F 'file=@meeting.mp3' \
  -F 'request={"enable_itn":true,"show_utterances":true}' \
  -F 'language=zh-CN'
```

- `file`：必填，单个音频文件
- `request`：可选 JSON 对象字符串；不传时默认 `{"model_name":"bigmodel"}`，
  传了但没写 `model_name` 也会补成 `bigmodel`
- `format`：可选；不传时按文件名后缀、文件 part 的 `Content-Type`、文件头推断
- `language`：可选，写入 `audio.language`
- 文件会被上传到同一个 S3 路径，然后 AgentGear 自动组装成
  `{"audio":{"url":...,"format":...},"request":{...}}` 的官方 submit JSON
  再发给火山。响应、`X-Api-Status-Code`、查询和计费流程与 JSON 提交完全相同
- 大小仍受 `audio.max_request_mb` 限制；需要 `s3.enabled`

## 4. AgentGear 配置

```yaml
gateways:
  - name: <GATEWAY_NAME>
    path: /<GATEWAY_PREFIX>
    upstream: https://openspeech.bytedance.com/api/v3
    protocol: seedasrauc
    timeout: 600
    enabled: true
    asr:
      api_key: "<DOUBAO_SPEECH_API_KEY>"
      resource_id: volc.seedasr.auc
      billing:
        enabled: true
        sub2api_url: "<SUB2API_URL>"
        api_key: ""            # 空：用调用方 sub2api Key；也可填固定 Key
        stub_api_key: ""
        model: "<BILLING_MODEL_ALIAS>"  # 独立计费别名，不要和一句话识别共用
        request_timeout_seconds: 10
        retry_interval_seconds: 30
```

媒体 Nginx 需要分别代理两个路径到同一 gateway prefix：

```nginx
location = /api/v3/auc/bigmodel/submit {
    proxy_pass http://<AGENTGEAR_INTERNAL_ADDR>/<GATEWAY_PREFIX>/api/v3/auc/bigmodel/submit;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header X-Api-Key $http_x_api_key;
    proxy_set_header X-Api-Request-Id $http_x_api_request_id;
    proxy_set_header Content-Type $content_type;
    proxy_read_timeout 600s;
    proxy_send_timeout 600s;
}

location = /api/v3/auc/bigmodel/query {
    proxy_pass http://<AGENTGEAR_INTERNAL_ADDR>/<GATEWAY_PREFIX>/api/v3/auc/bigmodel/query;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header X-Api-Key $http_x_api_key;
    proxy_set_header X-Api-Request-Id $http_x_api_request_id;
    proxy_set_header Content-Type $content_type;
    proxy_read_timeout 600s;
    proxy_send_timeout 600s;
}
```

## 5. 计费

- 使用独立 sub2api 计费别名 `<BILLING_MODEL_ALIAS>`，Token 模式，
  `input_price=0`。2.0 标准版后付费 0.8 元/小时、1 元=1 美元、1 token=1ms：
  `0.8 ÷ 3.6 = 0.2222222 $/MTok`，即 `0.000000222222 $/token`。
- submit 成功（`20000000`）时只写 `submitted` 任务记录，**此时不计费**。
- query 成功且 `audio_info.duration > 0` 时，把 duration 写进
  `BillingTask.BilledTokens`，走 sub2api Seedance stub 结算，
  `completion_tokens = duration_ms`。同一 task 重试或重复 query 不会重复扣费。
- `20000001` / `20000002` 原样返回，不计费；失败响应不计费。
- 查询必须带提交时的 `X-Api-Request-Id`；使用请求方 Key 计费时，AgentGear
  只允许同一 Key 查询该任务，其他 Key 返回 404 `task_not_found`。
- 结算失败的任务会保留 pending，由 AgentGear 按 `retry_interval_seconds` 重试。
