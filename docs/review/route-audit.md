# Route audit

```
host	ips	pinned	routed_ok	proxy_code
opencode.ai	8.47.69.0,8.6.112.0	yes	yes	200
api.opencode.ai	8.47.69.0,8.6.112.0	yes	yes	200
models.opencode.ai	8.47.69.0,8.6.112.0	yes	yes	200
app.opencode.ai	8.47.69.0,8.6.112.0	yes	yes	200
opncd.ai	104.21.35.65,172.67.214.215	yes	yes	410
integrate.api.nvidia.com	75.2.113.119,99.83.136.103	yes	yes	404
openrouter.ai	8.47.69.0,8.6.112.0	yes	yes	200
www.openrouter.ai	8.47.69.5,8.6.112.5	yes	yes	308
zenmux.ai	8.47.69.0,8.6.112.0	yes	yes	200
auth.openai.com	104.18.41.241,172.64.146.15	yes	yes	200
api.openai.com	162.159.140.245,172.66.0.243	yes	yes	421
chatgpt.com	8.47.69.0,8.6.112.0	yes	yes	200
chat.openai.com	104.18.37.228,172.64.150.28	yes	yes	308
platform.openai.com	104.18.33.45,172.64.154.211	yes	yes	200
generativelanguage.googleapis.com	172.217.112.4,172.217.113.4,172.217.114.4,172.217.115.4,172.217.116.4,172.217.117.4,172.217.118.4,172.217.119.4	yes	yes	404
gemini.google.com	142.251.150.2,142.251.151.2,142.251.152.2,142.251.153.2,142.251.154.2,142.251.155.2,142.251.156.2,142.251.157.2	yes	yes	200
aistudio.google.com	172.217.20.174	yes	yes	302
ai.google.dev	142.250.27.100,142.250.27.101,142.250.27.102,142.250.27.113,142.250.27.138,142.250.27.139	yes	yes	301
api.x.ai	8.47.69.0,8.6.112.0	yes	yes	421
grok.com	8.47.69.0,8.6.112.0	yes	yes	200
x.ai	8.47.69.0,8.6.112.0	yes	yes	403
api.experientiallabs.ai	104.18.10.67,104.18.11.67	yes	yes	404
```

## Вердикт
- Хостов проверено: 22; все `pinned=yes`, все `routed_ok=yes` (маршрут через VPN зафиксирован для каждого).
- Не 2xx/3xx (не поломка маршрута, а поведение сайта/ноды): `opncd.ai` 410, `integrate.api.nvidia.com` 404, `api.openai.com` 421, `generativelanguage.googleapis.com` 404, `api.x.ai` 421, `x.ai` 403, `api.experientiallabs.ai` 404.
- Остальные коды (200/301/302/308) — штатные ответы/редиректы через прокси; признаков потери маршрутизации нет.
