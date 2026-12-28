# 文字转语音 API

向 `POST /v1/audio/speech` 发送 JSON，成功时直接返回音频文件，不是 JSON 或下载链接。使用开通语音模型的本站 API Key。下方地址替换为你的站点域名，示例不带末尾的 `/v1`。

## 生成「你好」

```bash
# 运行前在环境变量 SUB2API_KEY 中配置本站 API Key
BASE_URL="https://your-site.example"
curl --fail --show-error --silent "$BASE_URL/v1/audio/speech" \
  -H "Authorization: Bearer $SUB2API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"tts-1","voice":"marin","input":"你好","response_format":"mp3"}' \
  -o nihao.mp3
```

不要把 API Key 写入公开网页或前端代码。接入已有客户端时，如果客户端会自动追加 `/audio/speech`，将基础地址设为 `https://your-site.example/v1`。

## 参数

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `model` | 是 | 使用分组已开放的语音模型，例如 `tts-1`。 |
| `voice` | 是 | 音色名称，例如 `marin`。可用音色取决于上游和模型。 |
| `input` | 是 | 要朗读的文字，最多 4,096 个 Unicode 字符。 |
| `response_format` | 否 | 默认 `mp3`，也可请求 `wav`、`opus`、`aac`、`flac` 或 `pcm`，保存时使用对应文件扩展名。 |
| `speed` | 否 | 语速，取值 0.25 到 4。 |
| `instructions` | 否 | 最多 4,096 个字符的朗读要求，仅部分模型支持。 |
| `stream_format` | 否 | 仅支持 `audio`，网关收到完整音频后返回，不支持 SSE。 |

## 排查

- **400**：检查必填字段、重复字段、文本长度、语速，以及模型支持的参数和音色。
- **401 / 403**：核对本站 Key、分组权限及访问策略。
- **404 / 503**：核对模型名称与分组，确认有可用的语音账号。
- **502**：上游请求失败，或返回了空内容、错误页面或与请求不符的音频格式。请记录请求时间和响应头中的 `X-Client-Request-ID`，不要发送完整 Key。

## 管理员配置

1. 在账号管理中编辑 OpenAI 平台的 API Key 账号，保留原有能力并勾选「语音合成 (TTS)」。OAuth 账号和未勾选的账号不会接收此接口的请求。
2. 如果使用模型白名单或模型映射，在原有条目之外添加 `tts-1` 或所需的映射。分组、渠道和用户 Key 的模型规则也需放行对应模型。
3. 在分组管理的「OpenAI 语音合成计费」中设置每百万输入字符的美元单价。留空默认 15，设为 0 表示该分组基础价免费。若配置了匹配的按次渠道定价，语音会优先取该定价，计量单位仍为百万字符。
4. 本站按 `input` 解码后的字符数折算，应用用户实际倍率。例如单价 15、倍率 0.2x 时，“你好”共 2 个字符，费用为 `15 × 2 / 1,000,000 × 0.2 = 0.000006` 美元。上游可能按音频用量计费，启用前请自行核价。

也支持无版本前缀的 `POST /audio/speech`。此接口只做文字转语音，不接收录音文件。
