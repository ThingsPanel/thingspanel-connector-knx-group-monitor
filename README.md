# ThingsPanel KNX 组地址监测与控制

连接器按明确配置的 KNX 组地址定期发送 GroupValueRead，并将返回的组值作为设备遥测上报。它面向通过 KNXnet/IP tunneling 暴露的反馈对象，不会自动猜测 ETS 点表，控制须在接入点显式授权。

## 支持范围

| 项目 | 当前支持 |
| --- | --- |
| 传输 | KNXnet/IP IPv4 tunneling，默认 UDP 3671 |
| 组地址 | ETS 三层地址，例如 `1/0/1`，需在接入点配置 |
| DPT | `1.001` 开关、`5.001` 百分比、`9.001` 二字节浮点、`14.056` IEEE 754 浮点 |
| 操作 | GroupValueRead、授权的 GroupValueWrite 与独立反馈回读 |
| 设备发现 | 按已配置组地址生成连接器设备，发现不扫描 KNX 总线 |

亮度点需配置实际反馈地址和 `5.001`。若某组对象没有配置读取响应，连接器会报读取失败。收到的值对应 ETS 点表类型，连接器不会推断字段的业务单位或设备含义。

## 安装和接入配置

使用 ThingsPanel Device Connector 安装流程部署镜像，并为运行实例配置平台托管身份、MQTT broker 和服务标识。镜像清单见 `device-connector.yaml`。通过平台接入点表单填写以下 JSON 对象。

```json
{
  "gateway_host": "192.0.2.10",
  "gateway_port": 3671,
  "source_id": "building-a-knx",
  "timeout_ms": 1500,
  "group_points": [
    {"address":"1/0/1", "name":"走廊灯反馈", "dpt":"1.001"},
    {"address":"1/0/2", "name":"走廊亮度反馈", "dpt":"5.001"}
  ]
}
```

上面的网关地址是文档示例，部署时应替换为经授权、可达的网关地址。`source_id` 应在同一逻辑 KNX 来源中保持稳定，不同来源请使用不同值。`group_points` 至少包含一个点，每项字段如下。

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `address` | 是 | 三层 KNX 组地址，格式为 `主/中/子` |
| `name` | 是 | 平台发现列表展示名称 |
| `dpt` | 是 | 当前支持 `1.001`、`5.001`、`9.001`、`14.056` |

接入点配置会作为凭据传给发现和轮询流程。不要把真实地址、凭据或客户点表提交到公开仓库。重复地址、非法范围、空名称和不支持的 DPT 会被拒绝。

## 遥测字段

每个组地址发现为一个平台设备。遥测对象包含 `group_address`、`dpt` 和 `value`。`value` 是按对应 DPT 解出的布尔值或数值。DPT 5.001 映射为 0 到 100 的百分比，DPT 9.001 映射为 KNX 二字节浮点数值，DPT 14.056 映射为 32 位 IEEE 754 浮点数值。

## 安全和运行边界

- 当前实现未支持 KNX Secure，不能用于要求 Secure 的网关或组通信。
- 默认关闭写入。授权后支持开关、绝对亮度与设定温度，场景尚未实现。
- 仅支持 IPv4 tunneling。没有实现 KNX 多播路由或总线扫描。
- 每个组地址单独建立隧道读取。大量点位部署前需验证轮询周期和网关并发承载。
- 只配置经授权的组地址。应在网络侧限制连接器到 KNX 网关的访问范围。
- 真实设备、真实点表和平台安装是否兼容，需要在项目环境独立验收。

## 开发检查

```sh
go test ./...
```

## 排障

- `gateway_host is required`：确认接入点 JSON 包含非空网关地址。
- `unsupported DPT`：确认 DPT 完全匹配当前支持表。
- `wait group response`：确认网关 UDP 3671 可达，并确认组对象已配置 GroupValueRead 响应。
- 发现有设备但没有遥测：确认平台绑定设备的 `remote_id` 对应组地址，并检查 DPT 与点表一致。
- 多点轮询失败：先用少量反馈地址和更短点表验证网关响应能力，再检查网络延迟及超时设置。

## 许可和依赖

本目录新增代码按 MIT 许可发布，见 `LICENSE`。Go SDK `github.com/thingspanel/device-connector-sdk-go v1.1.0` 和 Paho MQTT `v1.5.0` 的精确版本记录于 `go.mod`、`go.sum`。第三方依赖和上游参考记录见 `THIRD_PARTY_NOTICES.md`。

## 授权控制

接入点设置 `enable_control=true`，并为每个可控点配置 `write_address`。原 `address` 是独立反馈组地址，两者必须不同。绑定设备后，命令发送到 `plugin/knx-group-monitor/devices/command/<device_number>/<message_id>`，响应主题为 `devices/command/response/<message_id>`。响应 `result=0` 表示反馈读回匹配，`result=1` 表示失败或未确认。命令格式为 `{"method":"set_switch","params":{"value":true}}`。

支持方法 `set_switch`（DPT 1.001，布尔值）、`set_brightness`（DPT 5.001，0 到 100）、`set_temperature`（DPT 9.001，5 到 35 摄氏度）。温度区间是本插件控制范围，亮度和温度按照 DPT 可表达精度量化后比较反馈。命令不能携带组地址。进程内重复消息 ID、保留消息、未授权和过期绑定会被拒绝，重启后的消息 ID 去重不持久化。

## 1.1.1 网关连接配置


网关须支持普通 IPv4 UDP tunneling，允许 CONNECT_RESPONSE 返回的数据端点双向 UDP 通信。连接器保留已声明的本地 HPAI，按网关返回的数据端点发送四字节连接头报文，校验 ACK 通道、序号与状态。当前不提供 NAT 外部地址配置，部署时应保证网关可以直接访问连接器的本地 UDP 端点。

在 ETS 中为状态反馈对象启用读取响应，并核对可用的隧道个体地址。控制示例将 `write_address=1/1/1` 对应执行器写对象、`address=1/0/1` 对应独立状态反馈对象，DPT 为 `1.001`，同时设置 `enable_control=true`。组地址必须按项目 ETS 工程替换。UDP 丢包或错误 ACK 会报错，目前没有自动重发。
```json
{"gateway_host":"192.0.2.10","gateway_port":3671,"source_id":"floor1","enable_control":true,"group_points":[{"address":"1/0/1","write_address":"1/1/1","name":"灯光反馈","dpt":"1.001"}]}
```

### 独立协议校验

仅供开发测试使用。安装 Python 3.12、Go 和 Mosquitto（含命令行客户端），在仓库根目录执行下列命令。测试通过本地网关发送和回读，并使用 [XKNX](https://github.com/XKNX/xknx) 独立解析 KNXnet/IP 数据报和 cEMI 报文。XKNX 不随连接器分发。

```sh
python3 -m venv .venv
.venv/bin/python -m pip install xknx==3.11.0
for dpt in 1.001 5.001 9.001; do
  SIM_PYTHON="$PWD/.venv/bin/python" XKNX_VERIFY=1 TEST_DPT="$dpt" python3 -B protocol-tests/e2e.py
done
```
