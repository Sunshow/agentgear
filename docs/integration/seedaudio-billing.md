# SeedAudio 代理 + sub2api 计费接入

AgentGear 新增 `seedaudio` 协议网关：对客户端暴露火山方舟原生的同步音频生成接口
`POST /api/v3/contents/generations`，同时在同一挂载点下提供一个仅供 sub2api 调用的
**Seedance 计费 stub**。这样不需要修改 sub2api 源码，就能让它现有的 Seedance 任务
计费链路为 SeedAudio 扣费。

## 1. 链路

```text
客户端 ── SeedAudio 请求 ──▶ 独立媒体域名 Nginx ──▶ AgentGear (/volc/ark/api/v3/contents/generations)
                                  │  1. 用 Ark API Key 调用火山 /api/v3/contents/generations
                                  │  2. 成功后拿到响应 id 和 usage.duration_ms
                                  │  3. 持久化一条计费任务（bbolt）
                                  │  4. 调 sub2api：POST /api/v3/contents/generations/tasks
                                  │       model = 计费别名，body 带 agentgear_billing_task_id
                                  ▼
                               sub2api（Seedance handler）
                                  │  POST /api/v3/contents/generations/tasks
                                  ▼
                               AgentGear stub（/volc/ark/stub/...）→ {"id":"sa_..."}
                                  │
                                  │  5. AgentGear 调 sub2api：GET .../tasks/sa_...
                                  ▼
                               sub2api → GET AgentGear stub
                                  │  {"status":"succeeded","usage":{"completion_tokens":26000}}
                                  ▼
                               sub2api 按计费别名的输出 token 单价记账/扣费
客户端 ◀── 原样返回火山响应 ── AgentGear
```

关键点：

- stub 返回的 `completion_tokens` 是**按秒向上取整后的毫秒数**：
  `ceil(usage.duration_ms / 1000) × 1000`（1 token = 1 ms）。不足 1 秒按 1 秒计，
  与渠道按秒计费的口径一致。例如 `duration_ms = 25080` → `completion_tokens = 26000`。
- 计费发生在 Seedance 状态查询看到 `succeeded` 时，所以 AgentGear 每次结算都会
  先 `POST` 创建、再 `GET` 查询，两步缺一不可。
- stub 任务 id 由 `sha256(gateway 路径 + "\x00" + 火山响应 id)` 派生且固定为
  `sa_<32 hex>`。重试会复用同一个 id，sub2api 的 pending/claim 与持久化用量去重
  保证不会重复扣费。
- 计费任务在调用 sub2api 之前先落盘。同步尝试一次结算，失败后后台按
  `retry_interval_seconds`（默认 30s）重试；AgentGear 重启后继续重试固定 key 的任务。

## 2. AgentGear 配置

`proxy/configs/config.example.yaml` 已带示例。最小配置：

```yaml
gateways:
  - name: seedaudio
    path: /volc/ark
    upstream: https://ark.cn-beijing.volces.com/api/v3
    protocol: seedaudio
    timeout: 600                 # 覆盖 audio.request_timeout_seconds
    enabled: true
    audio:
      api_key: "你的火山方舟 Ark API Key"
      models:                    # 可选：客户端模型名 -> 实际发给 Ark 的模型/接入点
        doubao-seed-audio-1-5-261128: "ep-2026xxxx"
      billing:
        enabled: true
        sub2api_url: "http://127.0.0.1:8080"
        # 两种鉴权方式见第 4 节；留空表示用调用方的 Authorization Bearer
        api_key: ""
        # 必须和 sub2api 里专用 Seedance 账号的 api_key 完全相同
        stub_api_key: "change-me-stub-key"
        request_timeout_seconds: 10
        retry_interval_seconds: 30
        models:
          text: "seed-audio-text"
          reference: "seed-audio-reference"
          video_reference: "seed-audio-video-ref"
          dubbing: "seed-audio-dubbing"
          separation: "seed-audio-separation"

# 以下为共享默认值（一般不用写，默认值见括号）
audio:
  store_path: "./data/audio_tasks.db"
  task_ttl_hours: 72
  request_timeout_seconds: 600
  api_key: ""                    # 可作为所有 seedaudio 网关的默认 Ark key
  max_request_mb: 128
```

`billing.enabled: true` 时，`billing.sub2api_url` 和五个 `billing.models.*` 别名
都必须配置，否则网关启动失败。`audio.api_key` 是发送给火山的 key；如果
`billing.api_key` 也为空（按调用方 key 计费），则必须设置 `audio.api_key`，否则
调用方 token 会被当成火山 key 发往 Ark。

### 2.1 AgentGear 暴露的端点

| 端点 | 用途 |
|---|---|
| `POST <path>/api/v3/contents/generations` | SeedAudio 生成（同步），兼容 `/v3/contents/generations`、`/contents/generations` |
| `POST <path>/stub/api/v3/contents/generations/tasks` | sub2api Seedance 创建 stub（仅 `billing.enabled` 时开放） |
| `GET <path>/stub/api/v3/contents/generations/tasks/{id}` | sub2api Seedance 状态 stub（返回 succeeded + 按秒向上取整的计费用量） |

SeedAudio 请求除 `model` 按 `audio.models` 做映射外原样转发；`content`、
`audio_config`、`dubbing_config`、`include`、`output_format`、`watermark` 等字段
不做改写。上游非 2xx 响应原样透传且不记账；成功响应但缺少 `id` 或
`usage.duration_ms <= 0` 时只记录警告，不产生计费任务。

### 2.2 任务类型识别与计费别名

AgentGear 根据 `content[]` 识别火山官方的五类计费任务，并映射到
`billing.models` 中的 sub2api 模型别名：

| 识别 tier | 判定规则 | 对应官方任务 | 示例别名 |
|---|---|---|---|
| `separation` | 存在 `type=audio_url` 且 `role=separate_audio` | 音频分轨 | `seed-audio-separation` |
| `dubbing` | 存在 `type=video_url` 且 `role=dubbing_video` | 视频翻配 | `seed-audio-dubbing` |
| `video_reference` | 存在其它 `video_url`（含未写 role 的视频） | 多模态参考生音频（输入包含视频） | `seed-audio-video-ref` |
| `reference` | 无 `video_url`，但存在 `audio_url` 或 `image_url` 参考素材 | 多模态参考生音频（输入不含视频） | `seed-audio-reference` |
| `text` | 其余（只有 `text`，无视频/音频/图片参考） | 文生音频 | `seed-audio-text` |

注意：

- 按比例最高的档位归类：只要识别到视频就绝不会落到便宜的 `text` 档。
- 上游火山对请求参数合法性负责；AgentGear 只校验 JSON 对象、非空 `model`、
  非空 `content` 数组。

## 3. sub2api 侧配置（不改源码）

1. **专用 Seedance 账号**：账号管理 → 添加账号
   - 平台 `OpenAI`，类型 `API Key`；
   - Base URL 填 `http://<agentgear 地址>:9000/volc/ark/stub`
     （填 `http://.../volc/ark/stub/api/v3` 也可以，sub2api 会自动补
     `/contents/generations/tasks`）；
   - API Key 填与 AgentGear `billing.stub_api_key` **相同**的值
     （例如 `change-me-stub-key`）；
   - 在账号的「端点能力」里只勾选 `Seedance (Ark)`（至少包含它）。
   - 不要复用指向真实火山方舟的 Seedance 账号：真实 Seedance 账号会直接访问 Ark，
     不会经过 AgentGear 的 stub，SeedAudio 的计费任务也不会被 sub2api 看到。
2. **专用 OpenAI 分组**：开启「允许图片生成」媒体权限（Seedance 生成入口要求），
   把上面的账号加入该分组。
3. **分组模型白名单**：添加五个计费别名，例如：
   `seed-audio-text`、`seed-audio-reference`、`seed-audio-video-ref`、`seed-audio-dubbing`、`seed-audio-separation`。
4. **分组逐模型定价 → 添加模型价格**：每个别名一条，计费模式选 `token`：

   | 字段 | 值 |
   |---|---|
   | 输入价格 | `0` |
   | 输出价格（$/MTok） | 每分钟价格 ÷ 汇率 × 16.6667（见下） |
   | 其它缓存/图片价格 | 留空或 `0` |

   不需要给这些别名配置 model mapping；stub 忽略 `model` 字段，只读取顶层
   `agentgear_billing_task_id` 标记。即使 sub2api 账号配置了映射，stub 也能正常返回。
5. 用户 API Key 绑定该分组即可。客户端用该 `sk-...` 调 AgentGear。

> ⚠️ 不要把真实 Seedance 请求指向 stub：stub 只返回一段录音时长，不产生视频。
> 也不要把这组计费别名和真实 Seedance 流量混在同一分组里，否则真实 Seedance 任务
> 也会按音视频计费别名结算。

### 3.1 输出 token 单价换算

sub2api 按 `completion_tokens × 输出单价($/MTok) / 1,000,000 × 分组/用户/高峰倍率`
收费。stub 返回的 `completion_tokens = ceil(usage.duration_ms / 1000) × 1000`，
即不足 1 秒按 1 秒计，所以：

```text
sub2api 输出单价（USD / MTok）
  = 每分钟价格（USD） × 1,000,000 ÷ 60,000
  = 每分钟价格（USD） × 16.6667
```

火山方舟 SeedAudio 1.5 官方价格（元/分钟，2026-12 核对，实际以火山价格页为准）：

| 任务 | 火山官方刊例价（元/分钟） | 常见渠道 79 折（元/分钟） | 对应计费别名 | 按汇率 7.2 折算的刊例输出单价（$/MTok） | 79 折输出单价（$/MTok） |
|---|---:|---:|---|---:|---:|
| 文生音频 | 1.00 | 0.79 | `seed-audio-text` | 2.3148 | 1.8287 |
| 多模态参考生音频（输入不含视频） | 1.00 | 0.79 | `seed-audio-reference` | 2.3148 | 1.8287 |
| 多模态参考生音频（输入包含视频） | 6.00 | 4.74 | `seed-audio-video-ref` | 13.8889 | 10.9722 |
| 视频翻配 | 4.00 | 3.16 | `seed-audio-dubbing` | 9.2593 | 7.3148 |
| 音频分轨 | 0.35 | 0.2765 | `seed-audio-separation` | 0.8102 | 0.6400 |

官方 `docs.volcengine.com/docs/ark/model-pricing` 的音频生成模型表只公布第一列刊例价；
第二列是每组都恰好等于刊例价 × 0.79（即 79 折渠道价/资源包折扣，以你的渠道合同为准），
不是另一套任务类型。若想全组按 79 折向用户计价，也可以让计费别名填刊例价
（`text`/`reference` 为 $2.3148，其余为 $13.8889 / $9.2593 / $0.8102），再把**专用分组**的倍率设为 `0.79`；
若该分组还混用其他模型或倍率，则直接把上表最后一列填进各别名的输出价。

例如文生音频 90 秒：`duration_ms = 90000`，按 $2.3148/MTok 计
`90000 / 1e6 × 2.3148 ≈ $0.2083`（约 ¥1.50 ÷ 7.2）。若 `duration_ms = 3280`，
先向上取整到 4 秒，`completion_tokens = 4000`。视频翻配按 `usage.duration_ms`
（官方规则为输出音频时长）取整后计费，音频分轨也以响应的 `usage.duration_ms` 为准，
不要使用 `final_duration_ms`。价格和汇率变化时，只需改 sub2api 的别名输出单价，
不需要改 AgentGear 配置。

### 3.2 后续接入 doubao-seed-tts-3.0 的注意点

Seed TTS 3.0 不属于火山方舟 Content Generation API，不能塞进
`/api/v3/contents/generations`：

- 官方地址：`POST https://voice.cn-beijing.volces.com/api/v3/text-to-speech/{voice_id}/streaming`
- 鉴权：豆包语音控制台 API Key，通过 `X-Api-Key` 请求头（不是方舟 Ark Bearer Key）；
- 响应：`text/plain` 的 JSONL 流（`ready` / `audio` / `alignment` / `final` 事件），
  不是 SeedAudio 那样一次性 JSON；
- 计费：按计费字符数，后付费 `1.5 元/万字符`（资源包 1.47 / 1.44 / 1.38 / 1.32 元/万字符）；
  TTS 3.0 一个汉字算 2 个字符，其它字符/标点/空格各算 1 个字符，SSML 标签也计费；
- 只支持 3.0 音色，需要单独开通豆包语音服务与 API Key。

因此它应作为独立协议适配器（例如 `protocol: seedtts`）接入：客户端仍带 sub2api 用户 Key
（兼容 `X-Api-Key` 请求头），AgentGear 换成配置的语音 Key 请求上游；响应流式透传，
按请求文本规则统计计费字符，再走同一套 Seedance stub 思路结算（此时 stub 的
`completion_tokens = 本次计费字符数`，sub2api 输出单价 = 元/万字符 ÷ 汇率 × 100）。

URL 建议按上游家族分命名空间，而不是按具体模型命名：

```text
AgentGear 内部挂载：
  /volc/ark     -> protocol: seedaudio  上游 https://ark.cn-beijing.volces.com/api/v3
  /volc/voice   -> protocol: seedtts    上游 https://voice.cn-beijing.volces.com/api/v3

客户端（经独立媒体域名 + Nginx 独立 location，upstream 指向 AgentGear）：
  https://<媒体域名>/api/v3/contents/generations
  https://<媒体域名>/api/v3/text-to-speech/{voice_id}/streaming
```

`gateways[].path` 本身支持多段路径，现有 `/seedaudio` 也可以继续用；新部署建议直接用
`/volc/ark`、`/volc/voice` 这种按厂商/协议家族划分的挂载点。多协议同时开启时，
计费 stub 最好提升为一个共享的内部路径（同一任务库、同一 `stub_api_key`），
这样 sub2api 只需要配置一个 Seedance 计费账号；当前 SeedAudio 版本的 stub 位于
`<path>/stub/...`，接入 TTS 适配器时应一并做这个收敛。

## 4. 计费鉴权模式

`billing.api_key` 决定 AgentGear 以哪个 sub2api API Key 调计费接口：

### 模式 A：按调用方计费（推荐多用户）

- `billing.api_key` 留空；
- 客户端调用 AgentGear SeedAudio 时，在 `Authorization: Bearer <sub2api用户 Key>` 中带自己的 key；
- AgentGear 发请求给火山前，先 `GET {sub2api_url}/v1/usage` 校验该 key
  （兼容 simple mode）。key 无效直接返回 401/403，不消耗火山额度；
- 结算的 create/get 也用同一个调用方 key；
- 该 key 只保存在进程内存中用于失败重试，不写盘。AgentGear 重启后，未结算的
  按调用方 key 任务无法重试（仅在使用固定 key 模式下重启可恢复重试）。

### 模式 B：固定计费 Key（单租户/内部可信）

- `billing.api_key: "sk-某个固定 sub2api key"`；
- 所有 SeedAudio 用量的 sub2api 计费都记到这个 key 所属用户/分组；
- 网关不校验调用方 Bearer（`audio.api_key` 已配置时调用方甚至不需要带
  Authorization，token 仍会发给 Ark）；**只应对可信内网开放**，或在前面加自己的
  鉴权；
- 该模式的重试任务重启后可用固定 key 继续结算。

客户端示例（模式 A，独立媒体域名，Nginx 见 4.1）：

```bash
curl https://<媒体域名>/api/v3/contents/generations \
  -H "Authorization: Bearer sk-你的sub2api用户key" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "doubao-seed-audio-1-5-261128",
    "content": [{"type": "text", "text": "海浪拍打礁石，钢琴渐入"}],
    "output_format": "wav"
  }'
```

### 4.1 客户端地址：独立媒体域名 → 独立 location → AgentGear

sub2api 本身没有 `POST /api/v3/contents/generations` 这个同步音频生成路由，
因此客户端不能把该请求发给 sub2api 进程。**不要把媒体协议路径挂到 sub2api
同一个 `server_name` 下**，避免 `location =` 与 sub2api 的 `/api/v3/...` 路由互相
影响；推荐为音视频模型单独配置一个域名（例如 `media.example.com`），Nginx 里用
独立 `location` 把请求转给 AgentGear。客户端使用的仍是 sub2api 用户 API Key，
扣费主体仍是 sub2api，只是客户端请求不再经过 sub2api 的 HTTP 入口。

独立域名的 `server` 块只承载媒体模型协议，`upstream` 指向 AgentGear；没有匹配的
路径直接拒绝，不代理任何 sub2api 接口：

```nginx
upstream agentgear_media {
    server agentgear:9000;          # 同一 Docker 网络；跨机换内网地址
    keepalive 32;
}

server {
    listen 443 ssl;
    http2 on;
    server_name media.example.com;
    # ssl_certificate / ssl_certificate_key 按实际证书配置

    client_max_body_size 128m;

    # SeedAudio 1.5（同步音频生成）
    location = /api/v3/contents/generations {
        proxy_pass http://agentgear_media/volc/ark/api/v3/contents/generations;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header Authorization $http_authorization;
        proxy_set_header Content-Type $content_type;
        proxy_read_timeout 600s;
        proxy_send_timeout 600s;
    }

    # 备选：如果客户端直接使用 AgentGear 挂载前缀，也可只配一条前缀 location
    # location ^~ /volc/ark/ {
    #     proxy_pass http://agentgear_media;
    #     proxy_http_version 1.1;
    #     proxy_set_header Connection "";
    #     proxy_set_header Host $host;
    #     proxy_set_header Authorization $http_authorization;
    #     proxy_read_timeout 600s;
    #     proxy_send_timeout 600s;
    # }

    # 后续 TTS 3.0（接入 seedtts 适配器后启用；转给 /volc/voice）
    # location ^~ /api/v3/text-to-speech/ {
    #     rewrite ^/api/v3/(.*)$ /volc/voice/api/v3/$1 break;
    #     proxy_pass http://agentgear_media;
    #     proxy_http_version 1.1;
    #     proxy_set_header Connection "";
    #     proxy_set_header Host $host;
    #     proxy_set_header X-Api-Key $http_x_api_key;
    #     proxy_set_header Authorization $http_authorization;
    #     proxy_read_timeout 600s;
    #     proxy_send_timeout 600s;
    # }

    # 视频模型（Seedance 等）：示例，在 AgentGear 有对应 video 网关时启用。
    # 独立 location 匹配任务路径，不会与上面的同步生成路径冲突。
    # location ^~ /api/v3/contents/generations/tasks {
    #     rewrite ^/api/v3/(.*)$ /volc/video/api/v3/$1 break;
    #     proxy_pass http://agentgear_media;
    #     proxy_http_version 1.1;
    #     proxy_set_header Connection "";
    #     proxy_set_header Host $host;
    #     proxy_set_header Authorization $http_authorization;
    #     proxy_read_timeout 600s;
    #     proxy_send_timeout 600s;
    # }

    # 独立域名不提供其它路由，防止误把其它请求转到 AgentGear 或 sub2api
    location / {
        return 404;
    }
}
```

客户端配置：

- Base URL：`https://media.example.com/api/v3`（SeedAudio）
- 请求：`POST /contents/generations`
- Header：`Authorization: Bearer <sub2api 用户 API Key>`
- 不需要也不应该把客户端请求指向 sub2api 的地址；sub2api 只做后台计费。
- 如果使用 AgentGear 挂载前缀直连，Base URL 填
  `http://<agentgear>:9000/volc/ark/api/v3`，同样请求 `POST /contents/generations`。

客户端**不要**调用 sub2api 的 `/api/v3/contents/generations/tasks` 来生成音频：
那是异步 Seedance 视频任务协议，不是 SeedAudio 同步接口；本方案里它只承接计费用的
stub 和真实 Seedance 流量。AgentGear 的计费 stub 路径
`/volc/ark/stub/...` 只给 sub2api 内部账号直接访问（`sub2api_url` 与 stub
账号的 Base URL 都是内网地址），**不要**在媒体域名上暴露 stub 路径；上面示例用
`rewrite` 只转发官方路径，`location /` 返回 404，已经避免暴露。

## 5. 失败、重试与幂等

- **原子顺序**：火山成功 → 写 bbolt 计费任务（`pending`）→ 同步结算（失败仍会返回
  火山结果）。记录写入失败会记 error 日志，无法计费。
- **同步结算**：默认每次 sub2api HTTP 调用超时 10s；`settleTask` 总超时
  `2 × request_timeout_seconds + 1s`。结算失败只记 `last_error`/`attempts` 并告警，
  不把已生成的音频结果丢掉。
- **后台重试**：默认每 30s 扫描 `pending` 任务。固定 key 任务可直接重试；模式 A 的
  任务用内存里的调用方 key 重试，AgentGear 重启后跳过。
- **sub2api 侧去重**：同一 stub id 对应同一个 Seedance 任务。重试 create/get 时
  sub2api 的 `usage_billing_dedup`、pending/claim 会保证同一任务只记一次费用；
  AgentGear 这边 `settled` 后也不再重复结算。
- **超时窗口**：sub2api 的 Seedance pending 计费快照保留 24h、已结算 claim 保留
  48h。超过 24h 仍未成功的任务即使重试也无法再计费；请关注
  `seedaudio billing settlement failed` 日志。
- **TTL**：bbolt 计费任务默认保留 72h（`task_ttl_hours`）用于状态 stub 查询和重试。

## 6. 已知限制 / 语义提示

- sub2api 的计费粒度是**模型别名**：SeedAudio 通过五个别名区分价档，按
  `duration_ms` 向上取整到整秒后的毫秒数线性计费；sub2api 不会看到 `content`
  里的参考素材详情。
- 用量明细里 `model` 是计费别名（如 `seed-audio-text`）、端点显示为 Seedance 任务路径，
  `output_tokens` 实际是毫秒数。这是复用 Seedance 计费通道的预期代价，建议给这组别名
  加 `seed-audio-` 前缀方便筛选。
- 先出音频后结算：没有预扣/在途预留。并发任务可能把余额扣成负数或超过 API Key
  额度（与 sub2api 自身的异步视频任务结算行为一致）；如需严格防透支，应在网关前
  自行做并发/额度控制。
- AgentGear 只返回火山同步响应（含音频 URL 等 JSON）。若上游返回的音频产物需要下载，
  仍按火山返回的 URL 处理；本适配器不代理音频二进制内容。
- 非 2xx 响应、缺少 `usage.duration_ms`/`id` 的成功响应不计费；失败请求不会产生记录。
- 固定的 stub 只接受 JSON；`Content-Type` 非 `application/json`（如 multipart）返回 415。

## 7. 测试与排障

AgentGear 侧相关测试：

```bash
cd proxy
go test ./internal/audio ./internal/config -count=1
```

日志关键字：

- `seedaudio generation completed`：上游成功并已落盘计费任务（含 tier、别名、duration_ms、
  billed_duration_ms）；
- `seedaudio billing settled`：sub2api create + get 都成功；
- `seedaudio billing settlement failed`：某次结算失败，记录 `attempt` 与错误原因；
- `seedaudio billing credential rejected` / `seedaudio billing preflight failed`：模式 A
  的 sub2api key 预检失败，请求未发往火山。
