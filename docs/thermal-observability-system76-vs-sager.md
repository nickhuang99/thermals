<!-- doc-class: normative -->
# 散热/风扇可观测性：System76 EC 对照与 nick-sager 实测

## 结论先行

1. **本机（nick-sager，Clevo/TongFang NP5x_6x_7x_SNx，EC 7.3，BIOS 1.07.05LS1）**
   hwmon 里**没有任何 `fan*_input` / `pwm*`**。风扇由 EC 管，内核没有暴露转速；
   读 EC 寄存器需要 root + `ec_sys`（且 `ec_sys` 存在但未加载），按约束**不做、不加载、不碰 EC**。
2. **System76 的做法**（`system76_acpi` 内核驱动 + 开源 EC 固件）：固件在 EC 里维护
   `GFAN`（转速 <<8 | PWM 低 8 位）/ `GTMP`（温度）等 ACPI 对象，驱动通过
   `acpi_execute_simple_method` 的 `system76_get_index` 读出来，注册成普通 hwmon
   （`hwmon_fan` / `hwmon_pwm` / `hwmon_temp`，权限 0444，只读）。它**依赖 System76 自己的
   EC 固件提供这些 ACPI 对象**，本机（Clevo 系 EC）没有这些对象，因此无法复用驱动方案。
3. **本机可用的只读观测面**（无需 root，sysfs/procfs）：
   - thermal_zone：`acpitz` / `TCPU` / `TCPU_PCI` / `x86_pkg_temp` / `SEN2` / `SEN3` /
     `iwlwifi_1` / `INT3400 Thermal`；
   - hwmon：`coretemp`（Package id 0 + 每核）、`nvme`×2、`acpitz`、`iwlwifi_1`、`AC`；
   - 节流计数：`/sys/devices/system/cpu/cpu0/thermal_throttle/*`（package/core count +
     total_time_ms + max_time_ms）——**这是“过热降频”最直接的证据，且本机在持续增长**；
   - cpufreq：`scaling_cur_freq`、`scaling_governor`（powersave）、`intel_pstate/no_turbo`；
   - powercap：`intel-rapl:0` 的 `constraint_0_power_limit_uw` 可读（200 W），
     **`energy_uj` 不可读（permission denied，非 root）**；
   - cooling_device：除 32 个 `Processor` 存根外的 `TCC Offset`（cur=13 max=63）、
     `intel_powerclamp`；
   - GPU：`nvidia-smi` 可读温度/功耗/利用率/频率，**fan.speed 返回 `[N/A]`**；驱动处于
     Runtime D3 fine-grained，`/proc/driver/nvidia/gpus/<pci>/information` 可读型号、
     `power` 可读 Runtime D3 状态（**Notebook Dynamic Boost: Supported**）。
4. **零依赖落地**：新增只读命令 `gopi tool thermals [--json]`（`cmd/agent/cli_thermals.go`），
   把上述可读面汇总成一条命令的输出，并**明确声明风扇转速不可读及原因**（绝不编造 0 rpm）。
   不新增常驻进程/脚本/配置键，不需要 root。

## System76 对照表（来源：searchbot 抓取的 system76/ec、linux system76_acpi.c 源码，证据在
`~/.gopi/sessions/01a298ac…/evidence/04-system76-sources.txt`）

| 维度 | System76 | nick-sager 现状 | 可借鉴 / 结论 |
|---|---|---|---|
| 风扇转速 | EC 固件 `GFAN` → `hwmon fan*_input`（RPM） | hwmon 无 fan*_input | 不可复用：缺少 System76 EC 固件提供 ACPI `GFAN` 对象 |
| 风扇 PWM | `GFAN` 低 8 位 → `hwmon pwm*_input`（只读 0444） | 无 | 同上；本机要读必须 root + ec_sys，明确不做 |
| 温度 | EC `GTMP` → `hwmon temp*_input`（raw×1000） | thermal_zone + coretemp + nvme | 已有且更细；直接读 sysfs |
| 节流/降频 | EC 负责热保护 | `thermal_throttle` package/core 计数 + TCC Offset cooling device | 用 throttle 计数做证据，无需驱动 |
| 功耗上限（PL1/PL2） | EC/BIOS | powercap `constraint_0_power_limit_uw` = 200 W | 只读可读 |
| GPU | 无（System76 开源 EC 只覆盖 CPU/板载） | nvidia-smi + Runtime D3 + Dynamic Boost | NVIDIA 私有，只读 nvidia-smi |
| 依赖/权限 | 专用固件 + 内核驱动 | 零依赖 sysfs/procfs（+ 可选 nvidia-smi） | 零依赖实现 |

## 本机实测（原始输出见 evidence 文件）

- `evidence/01-local-hwmon-thermal.txt`：DMI、EC 7.3、hwmon 列表、`fan*/pwm*` 不存在、
  thermal_zone 8 个、cooling_device 列表。
- `evidence/02-modules-config.txt`：`system76_acpi.ko` 存在于内核树但别名只匹配
  `acpi*:17761776:*`（System76 专用）；`ec_sys.ko` 存在但未加载；无 `acpi_call`。
- `evidence/03-acpi-devices.txt`：`CLV0001:00` / `CLV0002:00`（Clevo ACPI 设备）无绑定驱动。
- `evidence/05-status-snapshot.txt`：实测时 `TCPU` 87 °C、`package_throttle_count` 368908、
  `package_throttle_total_time_ms` 55869、TCC Offset 13/63、nvidia-smi 47 °C / 16.53 W / 1365 MHz / 41 %、fan=[N/A]。
- 本轮实现后 `gopi tool thermals` 实测输出（2026-12-21 22:33）：throttle package count=442634
  total_ms=67794，验证计数确在增长（同一 hwmon 只读面）。

## 最小只读方案

新增 `gopi tool thermals [--json]`（`cmd/agent/cli_thermals.go`）：

- 读 DMI（product/bios/ec）、`thermal_zone*`、`hwmon*`（temp*_input 与 fan*_input）、
  `thermal_throttle`、cpufreq、powercap、cooling_device（跳过 Processor 存根）、
  nvidia-smi（有超时 3s，缺失只记为无）；
- 无风扇传感器时输出显式说明：`fan none exposed — no fan RPM/PWM sensor exposed by hwmon
  (EC-managed fans; reading EC registers needs root + ec_sys and is NOT attempted here)`；
- 不可读的源（如 `energy_uj`）写入 `note`，不静默当作 0（Rule 15）。

**需要操作员的一条 root 命令（文档化，未执行）**：
`sudo modprobe ec_sys` 只加载模块，不写；真正读风扇寄存器的偏移是 Clevo/TongFang 机型相关的
（模型未证实），属于**不做项**，不在本实现里。

## 明确不做项

- 不 `modprobe`、不读写 EC 寄存器、不写 `/sys` 任何文件；
- 不引入 nbfc-linux 等外部依赖（Rule 35 零依赖）；
- 不加常驻采样/守护进程（Rule 35/45）；不新增配置键（无需 knobs，命令无阈值）；
- 不刷 EC 固件；
- 不实现风扇 PWM 控制。

## 复现命令

```
go test ./cmd/agent/ -run 'TestThermals' -count=1
go build ./... && make build
./bin/gopi tool thermals
./bin/gopi tool thermals --json
go run internal/standards/testdata/commands-census.go . COMMANDS.md --check
go run internal/standards/testdata/mancensus.go . $(pwd)/bin/gopi --check
```
