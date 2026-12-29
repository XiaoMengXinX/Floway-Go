<h1 align="center">
  <img src="web/app/dist/client/assets/floway-blue-BX4cMS_0.svg" alt="Floway" width="120" height="120"><br>
  Floway-Go
</h1>

Floway-Go是面向编程助手和API客户端的自托管LLM网关。它提供Web管理面板，通过兼容OpenAI、Anthropic和Gemini的API接入ChatGPT、GitHub Copilot、Claude Code、Kimi Code、Azure、Vertex AI、Ollama及自定义HTTP服务。

服务端采用Go独立重写，移植基准为[Menci/Floway](https://github.com/Menci/Floway)的[`44436f24`](https://github.com/Menci/Floway/commit/44436f24b20ab60ea4cb24fc394212dda6ae14d0)。Dashboard和Plugin SDK沿用原版静态资源。

## 性能

在同一台Apple M1 Pro上，64并发时Go版的吞吐量达到原版的**3.24倍**，持续负载下的进程内存占用降低了**91.6%**。

| 指标 | 原版Node.js | Go版（4P） |
|---|---:|---:|
| 64并发吞吐量 | 1,293请求/秒 | **4,193请求/秒** |
| 256并发吞吐量 | 1,304请求/秒 | **3,985请求/秒** |
| 256并发P99延迟 | 332.66ms | **151.27ms** |
| 64并发持续60秒，RSS中位数 | 689.5MiB | **58.2MiB** |

两端使用内存SQLite和模拟上游，计时覆盖完整SSE响应，不含网络和模型推理。RSS包含各自的测试框架。[测试方法与单P结果](docs/benchmarks.md)

## 启动

在项目根目录设置管理员密码，再选择一种启动方式。请替换示例密码。

```sh
export ADMIN_KEY='replace-with-a-secret'
```

**Docker Compose**

```sh
docker compose up --build -d
```

默认向宿主机所有网络接口发布端口`8788`，数据保存在`floway-data`卷中。

**本地运行**（Go 1.27.4）

```sh
CGO_ENABLED=0 go build -trimpath -o floway ./cmd/floway
NODE_ENV=production FLOWAY_WEB_DIST_DIR="$PWD/web/app/dist/client" ./floway
```

默认只监听本机，数据保存在`./data`。

## 使用

打开<http://127.0.0.1:8788>，邮箱或用户名留空，用`ADMIN_KEY`登录。

1. 在 **Providers → Upstreams** 添加上游。
2. 在 **Services → API keys** 创建客户端密钥。
3. 将OpenAI兼容客户端的Base URL设为`http://127.0.0.1:8788/v1`，填入刚创建的密钥。编程助手也可以通过 **Agent Setup** 配置。

[运行配置](docs/configuration.md) | [架构](docs/architecture.md) | [兼容性](docs/known-quirks.md) | [MIT](LICENSE) | [第三方声明](NOTICE)
