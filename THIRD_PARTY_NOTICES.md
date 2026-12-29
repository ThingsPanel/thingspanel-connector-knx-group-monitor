# 第三方依赖和参考记录

## Go 运行依赖

- `github.com/thingspanel/device-connector-sdk-go v1.1.0`，ThingsPanel Device Connector SDK。Apache-2.0；官方追溯授权覆盖 v1.1.0，见 `licenses/device-connector-sdk-go/`。
- `github.com/eclipse/paho.mqtt.golang v1.5.0`，EPL-2.0 / EDL-1.0。
- 间接依赖版本见 `go.mod` 和 `go.sum`。没有将 XKNX 作为依赖。

## 仅作协议和行为参考

XKNX 上游仓库 <https://github.com/XKNX/xknx>，本次观察到 main SHA `7bf0afbb39ca4bc40e854231de5bb400d5a57637`。上游 LICENSE 为 MIT，项目配置标记 MIT，README 没有额外使用限制。本连接器未复制其代码、文档或样例。
