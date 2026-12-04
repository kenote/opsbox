[English](SECURITY.md) | 简体中文

# 安全策略

## 支持范围

仅最新 Release（当前 `0.3.x`）接收安全修复。

## 报告漏洞

请**不要**公开 Issue。请通过 GitHub 的 [Private vulnerability reporting](https://github.com/kenote/opsbox/security/advisories/new) 提交，附上：

- 影响版本与复现步骤
- 影响范围（本地越权、SSH 凭据泄露、命令注入、站点绕过等）
- 如有可能，给出修复建议

## 安全模型

- 只监听 `127.0.0.1`，用启动时生成的随机 token 鉴权
- 主机密码与应用密钥参数用 AES-256-GCM 加密存本地（`secret.key` 权限 0600）
- 私钥只读引用，不复制、不上传
- SSH 主机密钥首次记录（TOFU），指纹变化直接拒绝
- 所有远端命令经过参数校验与单引号转义，文件路径禁止穿越
