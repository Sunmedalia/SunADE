# 原生 Harness 评测

在仓库根目录运行离线评测。模型响应由固定脚本回放，工具在临时工作区中执行。编译场景会通过 Bash 运行本机 Go 工具链，验证通过后检查回滚结果。

```sh
go test -count=1 -v ./internal/agent/eval -run '^TestDeterministicHarnessEvalSuite$'
go test ./internal/agent/harness -run '^$' -bench BenchmarkActiveSessionProjection -benchmem
```

首次编辑成功率按场景声明的目标文件计算。预期拒绝和故意触发的工具错误不计入恢复率。验证率只统计工具实际执行的检查，测试代码的额外断言不计入。回放中的缓存、费用和 token 数来自脚本，不能据此推断线上收益。

## 可选的付费对照

将内置提供商 ID、带定价的模型和密钥分别放入环境变量 `DODO_EVAL_PROVIDER`、`DODO_EVAL_MODEL` 和 `DODO_EVAL_API_KEY`。不要将密钥写入仓库。

```sh
DODO_LIVE_EVAL=1 go test -count=1 -v ./internal/agent/eval -run '^TestLivePromptComparison$'
```

同一模型分别使用 v1 和 v2 查询同一个合成项目。仅开放 Read，两个版本共用两分钟超时，每版最多三步。每版在请求之间检查 0.05 美元的估算费用阈值，单次请求可能超出该值。该用例用于确认接入和答案正确性，不能代表完整编码任务的质量。
