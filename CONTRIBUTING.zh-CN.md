[English](CONTRIBUTING.md) | 简体中文

# 贡献指南

感谢愿意帮忙。这个项目很小，流程尽量轻。

## 开发环境

- Go 1.23+
- 不需要 Node.js：前端是 `web/app.js` + `styles.css` + `index.html`，通过 `go:embed` 打包

```bash
git clone https://github.com/kenote/opsbox.git
cd opsbox
make build   # bin/opsbox 与 bin/opsboxctl
make run
make test
make vet
```

## 提交前

- `make vet` 和 `make test` 必须通过，`gofmt` 格式干净
- 改前端后至少跑一次 `node --check web/app.js`
- 新增接口时同时更新 `README.md` 的能力表；新增应用包请放在 `internal/packages/builtin/<name>/`，并提供 `manifest.yaml` 与 `compose.yaml.tmpl`

## 提交信息

- 使用中文或英文均可，建议 `type: 摘要`，例如 `feat: 支持应用包导出`、`fix: 修复 SSH 端口保护判断`
- 一个提交只做一件事

## Pull Request

- 描述改动动机、验证方式（真机/本地 mock 均可）
- 涉及界面改动的附截图更佳
- 不引入与功能无关的格式化改动

## 安全问题

请勿在 Issue 中公开漏洞细节，按 [SECURITY.zh-CN.md](SECURITY.zh-CN.md) 私下报告。
