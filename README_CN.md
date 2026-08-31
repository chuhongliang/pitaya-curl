# pitaya-curl

`pitaya-curl` 是一个面向 Go 后端服务、风格接近 Axios 的轻量 HTTP
客户端。它只依赖标准库，客户端实例不可变且可并发复用；响应会在返回前完成限量读取并关闭，所有请求失败都统一为可检查的错误类型。

要求 Go 1.23 或更高版本。

## 安装

```bash
go get github.com/chuhongliang/pitaya-curl
```

## 快速开始

```go
client, err := curl.New(curl.Config{
	BaseURL: "https://api.example.com/v1",
	Timeout: 5 * time.Second,
	Headers: http.Header{"Accept": []string{"application/json"}},
})
if err != nil {
	log.Fatal(err)
}

var users []User
response, err := client.Get(
	context.Background(),
	"users",
	curl.QueryParam("page", "1"),
	curl.BearerAuth("token"),
	curl.DecodeJSON(&users),
)
if err != nil {
	if requestErr, ok := curl.AsError(err); ok {
		log.Printf("kind=%s status=%d retryable=%v", requestErr.Kind, requestErr.StatusCode, requestErr.Retryable)
	}
	log.Fatal(err)
}
log.Printf("request=%s status=%d users=%d", response.RequestID, response.StatusCode, len(users))
```

完整可编译示例位于 [`examples/basic`](examples/basic)。

## 客户端配置

`Config` 提供实例默认值。`New` 会复制映射和切片，并在安装传输层和重定向策略前浅克隆传入的 `http.Client`；`Clone` 可基于现有实例创建相互独立的新客户端。只要自定义 Transport 和 Interceptor 本身支持并发，客户端就可以安全地被多个 goroutine 共用。

| 配置 | 零值行为 |
| --- | --- |
| `BaseURL` | 请求必须提供绝对 HTTP(S) URL |
| `Timeout` | 整个操作 15 秒，包括重试等待 |
| `Headers` | 无默认请求头 |
| `MaxRequestBody` | 10 MiB |
| `MaxResponseBody` | 10 MiB |
| `MaxErrorBody` | 64 KiB |
| `MaxRedirects` | 最多 10 次重定向 |
| `AllowAbsoluteURLs` | 配置 BaseURL 后，绝对请求 URL 不得替换它 |
| `ValidateStatus` | 接受 HTTP 2xx |
| `Retry` | 只请求一次，不重试 |
| `HTTPClient` | 新建标准库客户端 |

`WithBaseURL`、`WithHeader`、`WithRetry`、`WithTransport`、
`WithValidateStatus` 和 `WithBodyLimits` 等 Option 可用于 `New` 或 `Clone`，并按传入顺序生效。

相对地址会拼到 BaseURL 的路径之后。例如 BaseURL
`https://example.com/api` 与 `users` 得到
`https://example.com/api/users`；以 `/users` 开头则会明确替换 BaseURL
路径。BaseURL 不允许包含账号信息、查询参数或片段。

## 请求

任意方法可调用 `Do`，常用方法可调用 `Get`、`Head`、`Post`、`Put`、
`Patch` 和 `Delete`。请求 Option 不会修改客户端：

| 目标 | RequestOption |
| --- | --- |
| 查询参数 | `QueryParam`、`Query` |
| 请求头 | `Header`、`Headers` |
| 鉴权 | `BearerAuth`、`BasicAuth` |
| 请求体 | `JSONBody`、`FormBody`、`BytesBody`、`RawBody`、`StreamBody`、`ReplayableStreamBody` |
| 单次策略 | `RequestTimeout`、`RequestValidateStatus`、`RequestRetry`、`RequestID` |
| JSON 响应 | `DecodeJSON`、`StrictJSON` |

字节、JSON 和表单请求体会被复制，可以安全重放。`StreamBody` 是一次性流；如果重试或 307/308 重定向需要再次读取，操作会返回
`ErrBodyNotReplayable`。能够为每次尝试创建新流时，应使用
`ReplayableStreamBody`。客户端总会关闭工厂返回的流。

```go
response, err := client.Post(
	ctx,
	"jobs",
	curl.JSONBody(map[string]any{"kind": "daily"}),
	curl.Header("Idempotency-Key", idempotencyKey),
)
```

请求和响应大小限制都在流式读写期间执行，已知超限的静态请求体会在进入 Transport 前直接拒绝。`Response` 包含复制后的响应头、已缓冲正文、请求 ID、整个操作耗时和尝试次数，底层网络响应体已经关闭。

## 错误处理

`Do` 的所有失败都是 `*curl.Error`。应使用 `errors.As`、`curl.AsError`
和 `errors.Is`，不要匹配错误字符串。

```go
response, err := client.Get(ctx, "users/42")
if err != nil {
	requestErr, ok := curl.AsError(err)
	if ok && requestErr.Kind == curl.ErrorStatus {
		// response 与 requestErr.Response 指向同一个已缓冲响应。
		log.Printf("unexpected status %d: %s", requestErr.StatusCode, response.Text())
	}
}
```

错误类别包括 `config`、`encode`、`interceptor`、`transport`、`timeout`、
`canceled`、`status`、`decode` 和 `body_too_large`。状态码失败、解码失败和响应超限会同时返回 Response 与 error。错误字符串不会包含响应正文，URL 中的所有查询值都会被替换为 `REDACTED`。

可配合 `errors.Is` 使用的哨兵错误包括：

- `ErrRequestBodyTooLarge`
- `ErrResponseBodyTooLarge`
- `ErrBodyNotReplayable`
- `ErrTooManyRedirects`

## 重试

重试必须显式启用，`MaxAttempts` 包含首次请求。默认允许的方法为 `GET`、
`HEAD`、`OPTIONS`、`PUT`、`DELETE`，默认状态码为 408、425、429、500、
502、503、504，传输错误也可以重试。这样不会意外重试非幂等请求。

```go
retry := curl.RetryConfig{
	MaxAttempts:       3,
	InitialDelay:      100 * time.Millisecond,
	MaxDelay:          2 * time.Second,
	Multiplier:        2,
	Jitter:            0.2,
	RespectRetryAfter: true,
}
client, err := curl.New(curl.Config{BaseURL: endpoint, Retry: retry})
```

如需重试 `POST`，必须把它加入 `Methods` 并使用可重放请求体。
`ShouldRetry` 可以替换默认的状态码/传输错误判断，但仍受方法白名单约束。重试等待会响应 context 取消与请求总超时；`Retry-After` 不会超过
`MaxDelay`。

## 拦截器与日志

Interceptor 会包装每次尝试和重定向的 Transport。进入时按声明顺序执行，返回时按相反顺序执行。

```go
client, err := curl.New(
	curl.Config{BaseURL: endpoint},
	curl.WithInterceptor(curl.LoggingInterceptor(logger)),
)
```

`LoggingInterceptor` 只记录方法、URL、请求 ID、耗时、状态码和错误，不记录请求/响应正文及请求头；URL 查询值统一替换为 `REDACTED`。

## 重定向与凭证安全

- 只接受 HTTP 和 HTTPS URL。
- 配置 BaseURL 后，只有显式设置 `AllowAbsoluteURLs` 或
  `WithAbsoluteURLs(true)`，绝对请求 URL 才能替换 BaseURL。
- 拒绝 URL 中的账号信息和片段。
- 跨源重定向会移除 `Authorization`、`Proxy-Authorization`、`Cookie`、
  `Set-Cookie`、`X-API-Key`，以及 `SensitiveHeaders` 或
  `WithSensitiveHeaders` 指定的请求头。
- 调用方设置的 `http.Client.CheckRedirect` 会被保留，并在本包安全检查后执行。

## 验证

```bash
gofmt -w .
go test -race -count=1 ./...
go vet ./...
go build ./...
```

## 许可证

MIT，见 [LICENSE](LICENSE)。
