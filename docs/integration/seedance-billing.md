# Seedance 2.0 / 2.5 / 2.5 Flash：AgentGear 原生网关 + sub2api 计费别名

> 状态（2026-12-19）：AgentGear `protocol: seedance` 已实现；sg02（`media.example.com`）已接入
> Seedance 2.5 Flash、2.5、2.0、2.0 Fast、2.0 Mini 五个模型（共 28 个别名），
> 其中 `doubao-seedance-2-5-flash-261115` 已完成真实任务计费验证。
> 客户端仍传官方模型 ID、`resolution` 和 `content`；计费别名由 AgentGear 内部选取，
> **分组倍率仍由 sub2api 分组统一相乘**。

## 1. 为什么需要 AgentGear

Sub2API 原生 Seedance 接口按 `usage.completion_tokens × 模型输出 token 单价` 计费，
同一个模型名只有一档价格；但 Ark 的 Seedance 价格同时取决于：

- 输出分辨率：480p / 720p / 1080p / 4k；
- 输入内容里是否包含视频（`content[].type == "video_url"`，即“含视”）；
- 模型本身：2.5 Flash 只支持 480p / 720p，2.5 支持 4 档分辨率。

如果只给 sub2api 直连 Seedance 账号配一个模型价，无法按以上档位自动计价。
本方案由 AgentGear 在请求侧识别档位，生成一个**计费模型别名**，再调用 sub2api
原生 Seedance 计费通道；真实上游生成仍由 AgentGear 转发，sub2api 只负责扣费。
客户端不需要改模型名。

## 2. 价格与计费别名（2026-12-19 截图原价）

“原价”是截图中的火山引擎刊例价；截图红字 7 折价**没有**写进渠道定价。
使用 `1 元 = 1 美元` 的口径（与仓库现有 SeedAudio / SeedTTS sub2api 配置一致），
`channel_model_pricing.output_price` 直接按 `$/M token × 10^-6` 填写：

| 客户端模型（官方 ID） | resolution | content 是否含视频 | 计费别名（sub2api model） | 原价 ¥/M token | sub2api `output_price` ($/token) |
|---|---|---:|---|---:|---:|
| `doubao-seedance-2-5-flash-261115` | 480p | 否（无视） | `seedance-2-5-flash-480p` | 46 | 0.000046 |
| `doubao-seedance-2-5-flash-261115` | 480p | 是（含视） | `seedance-2-5-flash-480p-with-video` | 28 | 0.000028 |
| `doubao-seedance-2-5-flash-261115` | 720p | 否（无视） | `seedance-2-5-flash-720p` | 46 | 0.000046 |
| `doubao-seedance-2-5-flash-261115` | 720p | 是（含视） | `seedance-2-5-flash-720p-with-video` | 28 | 0.000028 |
| `doubao-seedance-2-5-260628` | 480p | 否（无视） | `seedance-2-5-480p` | 70 | 0.000070 |
| `doubao-seedance-2-5-260628` | 480p | 是（含视） | `seedance-2-5-480p-with-video` | 42 | 0.000042 |
| `doubao-seedance-2-5-260628` | 720p | 否（无视） | `seedance-2-5-720p` | 70 | 0.000070 |
| `doubao-seedance-2-5-260628` | 720p | 是（含视） | `seedance-2-5-720p-with-video` | 42 | 0.000042 |
| `doubao-seedance-2-5-260628` | 1080p | 否（无视） | `seedance-2-5-1080p` | 77 | 0.000077 |
| `doubao-seedance-2-5-260628` | 1080p | 是（含视） | `seedance-2-5-1080p-with-video` | 46 | 0.000046 |
| `doubao-seedance-2-5-260628` | 4k | 否（无视） | `seedance-2-5-4k` | 31 | 0.000031 |
| `doubao-seedance-2-5-260628` | 4k | 是（含视） | `seedance-2-5-4k-with-video` | 19 | 0.000019 |
| `doubao-seedance-2-0-260128` | 480p | 否（无视） | `seedance-2-0-480p` | 46 | 0.000046 |
| `doubao-seedance-2-0-260128` | 480p | 是（含视） | `seedance-2-0-480p-with-video` | 28 | 0.000028 |
| `doubao-seedance-2-0-260128` | 720p | 否（无视） | `seedance-2-0-720p` | 46 | 0.000046 |
| `doubao-seedance-2-0-260128` | 720p | 是（含视） | `seedance-2-0-720p-with-video` | 28 | 0.000028 |
| `doubao-seedance-2-0-260128` | 1080p | 否（无视） | `seedance-2-0-1080p` | 51 | 0.000051 |
| `doubao-seedance-2-0-260128` | 1080p | 是（含视） | `seedance-2-0-1080p-with-video` | 31 | 0.000031 |
| `doubao-seedance-2-0-260128` | 4k | 否（无视） | `seedance-2-0-4k` | 26 | 0.000026 |
| `doubao-seedance-2-0-260128` | 4k | 是（含视） | `seedance-2-0-4k-with-video` | 16 | 0.000016 |
| `doubao-seedance-2-0-fast-260128` | 480p | 否（无视） | `seedance-2-0-fast-480p` | 37 | 0.000037 |
| `doubao-seedance-2-0-fast-260128` | 480p | 是（含视） | `seedance-2-0-fast-480p-with-video` | 22 | 0.000022 |
| `doubao-seedance-2-0-fast-260128` | 720p | 否（无视） | `seedance-2-0-fast-720p` | 37 | 0.000037 |
| `doubao-seedance-2-0-fast-260128` | 720p | 是（含视） | `seedance-2-0-fast-720p-with-video` | 22 | 0.000022 |
| `doubao-seedance-2-0-mini-260615` | 480p | 否（无视） | `seedance-2-0-mini-480p` | 23 | 0.000023 |
| `doubao-seedance-2-0-mini-260615` | 480p | 是（含视） | `seedance-2-0-mini-480p-with-video` | 14 | 0.000014 |
| `doubao-seedance-2-0-mini-260615` | 720p | 否（无视） | `seedance-2-0-mini-720p` | 23 | 0.000023 |
| `doubao-seedance-2-0-mini-260615` | 720p | 是（含视） | `seedance-2-0-mini-720p-with-video` | 14 | 0.000014 |

说明：

- **每个规格一个独立计费别名**：sg02 当前共 5 个模型、28 个规格别名：
  - Seedance 2.5 Flash：4 个（480p/720p × 无视/含视）
  - Seedance 2.5：8 个（480p/720p/1080p/4k × 无视/含视）
  - Seedance 2.0：8 个（480p/720p/1080p/4k × 无视/含视）
  - Seedance 2.0 Fast（`-260128`）：4 个（480p/720p × 无视/含视）；截图中带 `-s` 的 Fast 与它是同一个模型，不单独配置。
  - Seedance 2.0 Mini（`-260615`）：4 个（480p/720p × 无视/含视）
  即使 480p/720p 当前同价，渠道模型定价也分列，便于用量对账和以后分别调价。
- 截图红字折扣（2.0 为 7 折、Fast 为 4.5 折、Mini 为 3.5 折；
  2.5 / 2.5 Flash 为 7 折）**没有**写入渠道价；渠道价统一使用上表原价。
  2026-12-19 13:25 配置时曾按要求设为 1.0，后续分组倍率由用户在 sub2api 自行调整，以实际分组设置为准。
- 2026-12-19 初次接通时曾把同价的 480p/720p 合并为 4 个别名（`seedance-2-5-flash`、
  `seedance-2-5-flash-with-video`、`seedance-2-5`、`seedance-2-5-with-video`），
  后按规格拆开；旧别名已从渠道定价和配置移除，仅可能留在历史 usage_log 中。
- 2.5 的 4k 原价 19/31 低于 1080p 的 46/77，这是截图/火山当前价格表的内容。
- 最终用户单价 = 上表原价 × sub2api **分组倍率** × 用户/渠道该有的其他政策倍率。
  例如分组倍率 0.9 时，Flash 480p 无视频实际为 `46 × 0.9 = 41.4` ($/M token 口径)。
- `input_price` 填 0；Seedance 只按返回的 `completion_tokens` 计费，输出价即全部费用。
- 价格变化时只需改 sub2api 的别名单价；若新增分辨率/模型，在 AgentGear 的
  `video.billing.models` 增加映射即可，不用改代码。

## 3. 请求识别规则

AgentGear 在 **POST 创建任务** 时解析以下信息并持久化到任务记录：

- `model`：客户端传的官方模型 ID（精确匹配 `video.billing.models[].model`；忽略首尾空格）；
- `resolution`：小写化，缺省按 Ark 默认的 `720p`（`1080P`、`4K` 也会归一化）；
- 是否含视频：`content` 中任一项的 `type` 包含 `video` 或出现 `video_url` 对象；
  注意 **参考图片/音频不算“含视”**，只有视频输入算；
- 未匹配到任何档位时，AgentGear 在向上游创建任务**之前**返回
  `400 model_not_supported`，不会生成无法计费的视频任务。

只识别 body 里的 `resolution`；若客户端使用 Ark 文本命令参数（例如 `--rs 1080p`）而
body 未写 `resolution`，会按默认 720p 计费。使用本网关时请让客户端通过 body 的
`resolution` 字段传分辨率（推荐的官方方式）。

## 4. 完整链路

```text
客户端（Authorization: Bearer <sub2api 用户 Key>）
  │ POST /api/v3/contents/generations/tasks {官方 model, resolution, content, ...}
  ▼
media 域名 Nginx（仅转发公开任务路径，绝不暴露 /stub）
  │ rewrite /api/v3/... -> /volc/video/api/v3/...
  ▼
AgentGear protocol: seedance
  ├─ 校验 sub2api 用户 Key（GET /v1/usage）
  ├─ 根据 model + resolution + 含视 选择计费别名
  ├─ （若启用 S3）将 content[].image_url.url 中的 data:image/*;base64 转存 S3 并替换为 URL
  ├─ 用 video.api_key 向上游 Ark 兼容服务 POST 创建任务
  ├─ bbolt 保存 task: 上游 id、客户端模型、alias、凭据哈希、billing task id
  ▼
客户端轮询 GET /api/v3/contents/generations/tasks/{id}
  ▼
AgentGear 用 video.api_key 向上游 GET
  ├─ status=succeeded 且有正 usage.completion_tokens
  ├─ 写 SeedanceBillingRecord（id 为 sd_sha256(prefix + upstream id) 的 160 bit 派生）
  ├─ POST {sub2api}/api/v3/contents/generations/tasks   model=计费别名
  │      └─ sub2api 选择 Seedance 计费 stub 账号 → 回调
  │         AgentGear POST /volc/video/stub/api/v3/contents/generations/tasks
  │         → 返回 stub id
  ├─ GET {sub2api}/api/v3/contents/generations/tasks/{stub id}
  │      └─ sub2api 回调 stub GET → 返回 succeeded + 真实 completion_tokens
  │         → sub2api 按 alias 的 output token 单价记账一次
  └─ 把上游原始状态响应返回客户端
```

要点：

- 创建上游任务前会先做 sub2api 用户 Key 预检（`/v1/usage`）；失败不消耗上游额度。
- 只有客户端**轮询到 `succeeded`** 时才记账；上游 `failed`、运行中不计费。
- `usage.completion_tokens` 是上游真实返回值（同时包含参考视频与输出视频的 token），
  AgentGear **不会**按秒数或分辨率估算/伪造 token。
- 计费使用 sub2api 原生 Seedance 任务通道和该通道的幂等去重，任务 id 确定性生成，
  对同一任务重试 create+get 不会重复扣费。
- 扣费失败不会丢掉已成功生成的视频结果；任务记录保留 `BillingLastError` /
  `BillingAttempts`，后台每 `retry_interval_seconds`（默认 30s）重试；客户端再次轮询
  成功状态也会立即重试。
- **请求来源的 Key 只在内存保存用于重试**：AgentGear 重启后尚未结算的任务不会自动
  后台重试；只要客户端再轮询一次 `GET .../tasks/{id}`（带同一个 sub2api Key），就会
  恢复结算。固定 `billing.api_key` 模式则可重启后独立重试（多用户场景不建议）。
- 任务 GET/DELETE 要求同一个入站 Key（只存 SHA-256 哈希用于比对，不存原文）；
  别人拿到 task id 也无法读取或删除。上游错误和删除请求直接透传；删除不退款。
- `/stub/**` 只供 sub2api 内部 stub 账号使用，media 域名的 Nginx 配置不会转发它。

## 5. AgentGear 配置

`protocol: seedance` 挂在哪个 path 由部署决定；下面使用 `/volc/video`。

```yaml
gateways:
  - name: volc-seedance
    path: /volc/video
    upstream: https://token.xinhankr.com/api/v3   # 任意 Ark 兼容 base
    type: ""
    protocol: seedance
    timeout: 300
    enabled: true
    video:
      api_key: "<上游 Ark / token.xinhankr API Key>"
      billing:
        enabled: true
        sub2api_url: "http://sub2api:8080"
        # 多用户：留空，用客户端请求里的 sub2api 用户 Key；单测/管理员固定 Key 才填。
        # api_key: ""
        stub_api_key: "<sub2api Seedance 计费 stub 账号的 api_key>"
        request_timeout_seconds: 10
        retry_interval_seconds: 30
        models:
          - {model: doubao-seedance-2-5-flash-261115, resolution: 480p, video_input: false, billing_model: seedance-2-5-flash-480p}
          - {model: doubao-seedance-2-5-flash-261115, resolution: 480p, video_input: true,  billing_model: seedance-2-5-flash-480p-with-video}
          - {model: doubao-seedance-2-5-flash-261115, resolution: 720p, video_input: false, billing_model: seedance-2-5-flash-720p}
          - {model: doubao-seedance-2-5-flash-261115, resolution: 720p, video_input: true,  billing_model: seedance-2-5-flash-720p-with-video}
          - {model: doubao-seedance-2-5-260628, resolution: 480p,  video_input: false, billing_model: seedance-2-5-480p}
          - {model: doubao-seedance-2-5-260628, resolution: 480p,  video_input: true,  billing_model: seedance-2-5-480p-with-video}
          - {model: doubao-seedance-2-5-260628, resolution: 720p,  video_input: false, billing_model: seedance-2-5-720p}
          - {model: doubao-seedance-2-5-260628, resolution: 720p,  video_input: true,  billing_model: seedance-2-5-720p-with-video}
          - {model: doubao-seedance-2-5-260628, resolution: 1080p, video_input: false, billing_model: seedance-2-5-1080p}
          - {model: doubao-seedance-2-5-260628, resolution: 1080p, video_input: true,  billing_model: seedance-2-5-1080p-with-video}
          - {model: doubao-seedance-2-5-260628, resolution: 4k,    video_input: false, billing_model: seedance-2-5-4k}
          - {model: doubao-seedance-2-5-260628, resolution: 4k,    video_input: true,  billing_model: seedance-2-5-4k-with-video}
```

- `upstream` 可填 origin、`/api/v3`、`/v3` 或完整 `…/contents/generations/tasks`；
  网关内部归一化后使用 `/contents/generations/tasks`。
- `video.api_key` 只用于向上游发请求；入站请求的 Authorization 是 sub2api 用户 Key。
- `video.models` 仍是可选的客户端模型 → 上游模型映射；Seedance 原生模型默认原样转发。
- `video.billing.models` 是映射清单（顶层 `video.billing.enabled=false` 时不启用计费/stub）。
- 该协议复用 `video.store_path`，bbolt 里另有一个 `seedance_billing_tasks` bucket 保存
  stub 计费记录；不会和 orlucky 任务冲突。

### 5.1 S3 对象存储（Base64 输入图片自动转 URL）

当客户端在 `content[].image_url.url` 中直接传入多 MB 的 `data:image/...;base64,...` 时，跨境转发至上游容易触发客户端 30 秒超时断开。开启顶层 `s3` 配置（或通过 WebUI **Settings → S3 Storage** 保存并热生效，亦支持 `AGENTGEAR_S3_*` 环境变量）后：

1. AgentGear **先完成鉴权与 `sub2api` `/v1/usage` 预检**（防止无效 Key 写入对象存储）；
2. 自动识别 `content[].image_url.url` 中的 `data:` 图片（嗅探真实图片魔数校正 `Content-Type` 与扩展名，单请求内相同图片自动去重，多图最多 4 并发上传）；
3. 以 `<prefix>YYYY/MM/DD/<sha256>.<ext>` 写入 S3 兼容存储（兼容 AWS S3、Cloudflare R2、阿里云 OSS、火山引擎 TOS、MinIO）；
4. 配了 `public_base_url` 返回公开直链，留空则生成有效期 `presign_expiry_hours` 的预签名下载链接，原地替换 `image_url.url`（完整保留 `role` 及顶层未知扩展字段）后再发往上游。

```yaml
s3:
  enabled: true
  endpoint: "https://<account_id>.r2.cloudflarestorage.com" # AWS 官方可留空
  region: "auto"
  bucket: "my-media-bucket"
  access_key_id: "<AK>"
  secret_access_key: "<SK>"
  prefix: "images/"
  force_path_style: false          # MinIO 等路径风格桶设为 true
  public_base_url: ""              # 填写 CDN/公开桶域名则返回直链；留空返回 presigned URL
  presign_expiry_hours: 24
  max_image_bytes: 33554432        # 单张图片解码后上限（默认 32 MiB）
```

> 若某个单独的 Seedance 网关不希望启用转存，可在该网关下设置 `video.s3_enabled: false` 局部关闭。

## 6. sub2api 侧配置（sg02 当前做法）

sg02 现有五个 Seedance 分组（均为 `platform=openai`、`allow_image_generation=true`；倍率由分组设置自行维护）：

| group | 名称/模型 |
|---:|---|
| 80 | `doubao-seedance-2-5-flash-261115` |
| 83 | `doubao-seedance-2-5-260628` |
| 84 | `doubao-seedance-2-0-260128` |
| 85 | `doubao-seedance-2-0-fast-260128` |
| 87 | `doubao-seedance-2-0-mini-260615` |

历史 `sd25f` Key（821）和 `doubao-seedance-2-5-flash-261115` Key（824）都绑定 group 80。
group 80 的计费渠道也带全部 28 个别名，因此 group 80 的 Key 可以调用全部 SD 模型
（按 group 80 的倍率计费）；其他分组需另行创建 API Key。

1. **计费通道**：channel `seedance`（sg02 id 7），`billing_model_source=channel_mapped`，
   通过 `channel_groups` 关联到 group 80 / 83 / 84 / 85 / 87。`channel_model_pricing`
   有 28 条（每规格一条）`billing_mode=token`、`input_price=0` 的以上别名单价（原始刊例价）。
   `channels.model_mapping={}`；模型档位由 AgentGear 选择后直接作为 billing model 请求。
2. **唯一账号**：把原来直连 token.xinhankr 的 Seedance 账号（sg02 id 234）移出 group 80；
   新建 `volc-seedance-billing-stub`（sg02 id 237），复制现有 SeedAudio stub 的凭证并把：
   - `base_url` 改为 `http://agentgear:9000/volc/video/stub`
   - `openai_capabilities` 保持 `["seedance"]`
   - `credentials.model_mapping` 包含全部 28 个计费别名 → 同名
   - 加入 group 80、83、84、85、87（优先级 1）
   每组只能让这个 stub 账号参与 Seedance 路由；如果保留旧的直连账号在组里，sub2api 可能
   把 billing 请求发给真实上游，导致 `503 No eligible Seedance accounts` 或错误计费。
3. **渠道缓存**：通过 SQL 直接改 scheduler 快照涉及的表后，插入
   `INSERT INTO scheduler_outbox (event_type) VALUES ('full_rebuild');` 让 sub2api
   重建账号调度快照；如果 channel / channel model pricing 也有缓存，等待缓存失效或按
   运维习惯滚动重启 sub2api。sg02 实测插 outbox 后 30 秒内 AgentGear 重试成功。
4. stub 的 `credentials.api_key` 与 AgentGear `video.billing.stub_api_key` 一致；
   不要泄露出站。AgentGear 的 stub 路由只在容器内网 `agentgear:9000` 可见。

> 如果只用 sub2api 直连账号且不插入 AgentGear，则只能按模型配一档价；要分档就得让
> 客户端自己选不同模型别名。本方案的目的正是让客户端保持官方模型 ID 不变。

## 7. media Nginx（sg02 `media.example.com`）

在 443 server 的 `location / { return 404; }` 之前加入（媒体域名只开放公开任务路径）：

```nginx
location ^~ /api/v3/contents/generations/tasks {
    rewrite ^/api/v3/(.*)$ /volc/video/api/v3/$1 break;
    proxy_pass http://agentgear_media;

    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header X-Api-Key $http_x_api_key;
    proxy_set_header Content-Type $content_type;

    proxy_buffering off;
    proxy_request_buffering off;
    proxy_read_timeout 600s;
    proxy_send_timeout 600s;
    proxy_connect_timeout 30s;
}
```

- 既有 `location = /api/v3/contents/generations`（SeedAudio 同步生成）是精确匹配，不会
  与 tasks 前缀冲突。
- sg02 的 host nginx 是旧版 1.18，实际对外是 `nginx-edge` 容器（1.30）；校验/重载要进
  容器执行：`docker exec nginx-edge nginx -t && docker exec nginx-edge nginx -s reload`。
  不要在 sg02 执行宿主 `nginx -t`（会被已有 `http2` 指令误报）。
- `stub`、`/volc/*` 等路径仍落到 `location /` 返回 404。

## 8. 客户端示例

```bash
# 创建任务（模型、分辨率、content 用 Ark 原生格式；Key 是 sub2api 用户 Key）
curl -sS https://media.example.com/api/v3/contents/generations/tasks \
  -H "Authorization: Bearer $SUB2API_USER_KEY" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "doubao-seedance-2-5-flash-261115",
    "content": [{"type": "text", "text": "一只橘猫在草地上慢慢走"}],
    "resolution": "480p",
    "duration": 4,
    "ratio": "16:9",
    "watermark": false
  }'
# → {"id":"cgt-..."}

# 轮询到 succeeded；必要时把上面的 Key 一起带上（同一 Key）
curl -sS https://media.example.com/api/v3/contents/generations/tasks/cgt-... \
  -H "Authorization: Bearer $SUB2API_USER_KEY"
```

含视频输入时，在 `content` 加一项（参考视频是输入素材，不是输出产物）：

```json
{"type":"video_url","video_url":{"url":"https://example.com/reference.mp4"}}
```

## 9. 验证与排障

AgentGear 单测（不产生上游费用）：

```bash
cd proxy
go test ./internal/video -run Seedance -count=1
go test ./internal/config -count=1
go test -race ./...
```

日志关键字（`docker logs agentgear`）：

- `seedance task created`：含 task_id、客户端 model、resolution、video_input、billing_model；
- `seedance billing credential rejected` / `seedance billing preflight failed`：入站 Key
  未通过 sub2api 预检；未创建上游任务；
- `seedance billing settlement failed`：billing create/get 某次失败，含 attempt 与
  `BillingLastError`；后台会重试；
- `seedance billing settled`：sub2api 已按 alias 记账完成。

2026-12-19 在 sg02 的一次真实验证：

- 请求：Flash 2.5 官方模型，480p、4 秒、无视频输入，通过
  `https://media.example.com/api/v3/contents/generations/tasks` 创建；
- 上游任务 `cgt-20261219043242-5af42` 在轮询到 `succeeded` 时返回
  `usage.completion_tokens = 38830`（AgentGear 原样使用该值计费）；
- 初次计费因 sub2api 账号池快照未刷新返回 `503 No eligible Seedance accounts`；
  插入 `full_rebuild` 后 AgentGear 自动重试第 3 次成功；
- sub2api `usage_logs.id=7679194`：`model=seedance-2-5-flash`、`account_id=237`、
  `group_id=80`、`api_key_id=821`、`output_tokens=38830`、`actual_cost=1.78618`、
  `rate_multiplier=1.0`（`38830 × 0.000046 = 1.78618`）。用户分组倍率未调整（1.0）。

> 真实测试会产生上游费用，重复联调前先确认余额和是否需要使用测试 Key。
> 备注：上节 `usage_logs.id=7679194` 是 12 个别名拆分前的首次联调记录，因此其中 `model` 还是旧的合并别名 `seedance-2-5-flash`；金额与 token 对应关系不受影响。拆规格后的配置/渠道已按别名核对一致（未再产生上游费用）。

### 2026-12-19 13:25 — 扩充 Seedance 2.0 系列

- 按用户提供的四张价格截图新增：
  `doubao-seedance-2-0-260128`、`doubao-seedance-2-0-fast-260128`、
  `doubao-seedance-2-0-fast-260128-s`、`doubao-seedance-2-0-mini-260615`。
- sg02 AgentGear `video.billing.models` 从 12 条扩到 32 条（6 模型 × 各规格别名）；
  随后按用户要求移除与 `fast` 重复的 `doubao-seedance-2-0-fast-260128-s`（4 条），
  最终为 **28 条 / 5 个模型**。计费别名命名规则仍为
  `seedance-<系列>-<分辨率>[-with-video]`。
- Sub2API 新建 group 84–87（名称同模型 ID），并把所有 6 个 Seedance 分组倍率
  统一设为 `1.0`；channel 7 `seedance` 重新写入 32 条原价渠道定价；
  stub 账号 237 的 `model_mapping` 扩到 32 个别名，并加入所有 6 个分组。
- 13:40 按用户纠正：`doubao-seedance-2-0-fast-260128-s` 与
  `doubao-seedance-2-0-fast-260128` 是同一个模型。已从 AgentGear 映射、channel 7
  定价、stub mapping 中删除 `seedance-2-0-fast-s-*` 四个别名，并删除无 Key、无用量、
  无引用的 group 86。最终：5 个模型、28 个别名、5 个分组（80/83/84/85/87）。
  其他分组现有倍率未改动（由用户自行维护）。
- 已核对：AgentGear 的 28 别名集合 = channel 7 的 28 定价别名集合 = stub 账号的
  28 个映射键；未为新分组创建 API Key，也未产生上游费用。
