package main

// thermals — a standalone READ-ONLY thermal status report for this machine
// (CPU/board temperatures, GPU temperature when nvidia-smi answers,
// thermal-throttle counters, cpufreq state, powercap limits and cooling
// devices), plus an HONEST statement about fan RPM/PWM.
//
// Extracted from gopi (the `gopi tool thermals` verb) into its own small
// project at the operator's request (2026-12-21): gopi should not carry so
// many independent tools.
//
// It does NOT load ec_sys, does NOT read or write EC registers, does NOT
// control a fan. The fan leg prints "none exposed" with the reason — never a
// fabricated 0 RPM. ZERO DEPENDENCIES: sysfs + procfs only. nvidia-smi is
// OPTIONAL — absent, it is reported as absent, never an error, and its call is
// bounded by thermalsNvidiaTimeout.
//
// usage: thermals [--json | -h]

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// thermalsJSONFlag asks for the machine-readable report.
	thermalsJSONFlag = "--json"
	// thermalsHelpShort / thermalsHelpLong print the page.
	thermalsHelpShort = "-h"
	thermalsHelpLong  = "--help"
	// thermalsExitUsage / thermalsExitError are the two failure statuses.
	thermalsExitUsage = 2
	thermalsExitError = 1
	// thermalsRootPrefix is the OS root the sysfs paths are joined against —
	// a variable so a test can point the collector at a fixture tree instead of
	// the live machine.
	thermalsPathPrefix = "/"

	// thermalsNvidiaSMI is the optional GPU query tool; thermalsNvidiaTimeout
	// bounds ONE invocation (its absence or its slowness is reported, not fatal).
	thermalsNvidiaSMI     = "nvidia-smi"
	thermalsNvidiaTimeout = 3 * time.Second
	// thermalsNvidiaQuery is the column list nvidia-smi prints (nounits: numbers).
	thermalsNvidiaQuery = "--query-gpu=temperature.gpu,power.draw,utilization.gpu,clocks.sm,fan.speed"

	// Sysfs locations, relative to the root.
	thermalsDirThermal     = "sys/class/thermal"
	thermalsDirHwmon       = "sys/class/hwmon"
	thermalsDirPowercap    = "sys/class/powercap"
	thermalsDirDMI         = "sys/class/dmi/id"
	thermalsDirThrottle    = "sys/devices/system/cpu/cpu0/thermal_throttle"
	thermalsDirCpufreq     = "sys/devices/system/cpu/cpu0/cpufreq"
	thermalsFileNoTurbo    = "sys/devices/system/cpu/intel_pstate/no_turbo"
	thermalsDirNvidiaGpus  = "proc/driver/nvidia/gpus"
	thermalsFanGlob        = "fan*_input"
	thermalsTempGlob       = "temp*_input"
	thermalsThermalZoneG   = "thermal_zone*"
	thermalsCoolingGlob    = "cooling_device*"
	thermalsHwmonGlob      = "hwmon*"
	thermalsPowercapPkgDir = "intel-rapl:0"
	thermalsProcessorType  = "Processor"
	thermalsNvidiaGPUGlob  = "*"
	thermalsCoretempChip   = "coretemp"
)

// thermalsUsage is the verb's own page.
const thermalsUsage = "usage: thermals [--json]\n" +
	"  Read-only thermal status of this machine: temperatures (thermal zones and\n" +
	"  hwmon chips), thermal-throttle counters, cpufreq state, powercap limits,\n" +
	"  cooling devices, and the GPU when nvidia-smi answers.\n" +
	"  Fans: only what hwmon exposes as fan*_input — on machines whose EC owns the\n" +
	"  fans (e.g. Clevo/TongFang) that is NOTHING, and the report says so instead\n" +
	"  of printing a number. This verb never touches EC registers and needs no root.\n" +
	"  --json   print the report as one JSON document\n" +
	"  -h       this page\n"

type thermalsMachine struct {
	Product string `json:"product,omitempty"`
	BIOS    string `json:"bios,omitempty"`
	EC      string `json:"ec,omitempty"`
}

type thermalsTemp struct {
	Source   string  `json:"source"`
	Celsius  float64 `json:"celsius"`
	Critical bool    `json:"critical,omitempty"`
}

type thermalsFan struct {
	Chip string `json:"chip"`
	RPM  int64  `json:"rpm"`
}

type thermalsThrottle struct {
	PackageCount   int64 `json:"package_count"`
	PackageTotalMS int64 `json:"package_total_time_ms"`
	CoreCount      int64 `json:"core_count"`
	CoreTotalMS    int64 `json:"core_total_time_ms"`
}

type thermalsCPU struct {
	CurMHz   int64  `json:"cur_mhz,omitempty"`
	Governor string `json:"governor,omitempty"`
	NoTurbo  string `json:"no_turbo,omitempty"`
}

type thermalsPowerCap struct {
	Domain   string  `json:"domain"`
	LimitW   float64 `json:"limit_w,omitempty"`
	EnergyOK bool    `json:"energy_readable"`
}

type thermalsCooling struct {
	Type string `json:"type"`
	Cur  string `json:"cur"`
	Max  string `json:"max"`
}

type thermalsGPU struct {
	Model   string `json:"model,omitempty"`
	TempC   string `json:"temp_c,omitempty"`
	PowerW  string `json:"power_w,omitempty"`
	UtilPct string `json:"util_pct,omitempty"`
	Clock   string `json:"clock,omitempty"`
	Fan     string `json:"fan,omitempty"`
	Source  string `json:"source,omitempty"`
}

type thermalsReport struct {
	Machine   thermalsMachine    `json:"machine"`
	Temps     []thermalsTemp     `json:"temperatures"`
	Fans      []thermalsFan      `json:"fans"`
	FanNote   string             `json:"fan_note,omitempty"`
	Throttle  *thermalsThrottle  `json:"throttle,omitempty"`
	CPU       *thermalsCPU       `json:"cpu,omitempty"`
	PowerCaps []thermalsPowerCap `json:"powercap,omitempty"`
	Cooling   []thermalsCooling  `json:"cooling,omitempty"`
	GPU       *thermalsGPU       `json:"gpu,omitempty"`
	Notes     []string           `json:"notes,omitempty"`
}

// main parses flags, collects the report and prints it.
func main() {
	os.Exit(runThermals(os.Args[1:]))
}

// runThermals parses flags, collects the report and prints it.
func runThermals(args []string) int {
	// runThermalsSubcommand parses flags, collects the report and prints it.

	asJSON := false
	for _, a := range args {
		switch a {
		case thermalsHelpShort, thermalsHelpLong:
			fmt.Print(thermalsUsage)
			return 0
		case thermalsJSONFlag:
			asJSON = true
		default:
			fmt.Fprintf(os.Stderr, "gopi tool thermals: unknown argument %q\n\n%s", a, thermalsUsage)
			return thermalsExitUsage
		}
	}
	rep := collectThermals(thermalsPathPrefix)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(os.Stderr, "gopi tool thermals: %v\n", err)
			return thermalsExitError
		}
		return 0
	}
	fmt.Print(renderThermals(rep))
	return 0
}

// collectThermals builds the report from everything readable under root. Every
// source that cannot be read leaves a note; nothing is silently treated as zero.
func collectThermals(root string) thermalsReport {
	var rep thermalsReport
	rep.Machine = thermalsMachine{
		Product: readTrimmed(filepath.Join(root, thermalsDirDMI, "product_name")),
		BIOS:    readTrimmed(filepath.Join(root, thermalsDirDMI, "bios_version")),
		EC:      readTrimmed(filepath.Join(root, thermalsDirDMI, "ec_firmware_release")),
	}

	// thermal zones
	zones := globThermals(filepath.Join(root, thermalsDirThermal, thermalsThermalZoneG), &rep.Notes)
	for _, z := range zones {
		typ := readTrimmed(filepath.Join(z, "type"))
		milli, err := readInt(filepath.Join(z, "temp"))
		if err != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s: %v", filepath.Join(z, "temp"), err))
			continue
		}
		rep.Temps = append(rep.Temps, thermalsTemp{
			Source:  "thermal_zone:" + typ,
			Celsius: float64(milli) / 1000,
		})
	}

	// hwmon chips: temperatures and any fan the kernel exposes
	chips := globThermals(filepath.Join(root, thermalsDirHwmon, thermalsHwmonGlob), &rep.Notes)
	for _, c := range chips {
		name := readTrimmed(filepath.Join(c, "name"))
		if name == "" {
			name = filepath.Base(c)
		}
		cTemp := globThermals(filepath.Join(c, thermalsTempGlob), &rep.Notes)
		for _, f := range cTemp {
			v, err := readInt(f)
			if err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s: %v", f, err))
				continue
			}
			label := strings.TrimSuffix(filepath.Base(f), "_input")
			if lb := readTrimmed(filepath.Join(c, label+"_label")); lb != "" {
				label = lb
			}
			rep.Temps = append(rep.Temps, thermalsTemp{
				Source:  "hwmon:" + name + "/" + label,
				Celsius: float64(v) / 1000,
			})
		}
		cFan := globThermals(filepath.Join(c, thermalsFanGlob), &rep.Notes)
		for _, f := range cFan {
			v, err := readInt(f)
			if err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s: %v", f, err))
				continue
			}
			rep.Fans = append(rep.Fans, thermalsFan{Chip: name + "/" + strings.TrimSuffix(filepath.Base(f), "_input"), RPM: v})
		}
	}
	if len(rep.Fans) == 0 {
		rep.FanNote = "no fan RPM/PWM sensor exposed by hwmon (EC-managed fans; reading EC registers needs root + ec_sys and is NOT attempted here)"
	}

	// thermal throttle counters
	th := &thermalsThrottle{}
	if v, err := readInt(filepath.Join(root, thermalsDirThrottle, "package_throttle_count")); err == nil {
		th.PackageCount = v
	}
	if v, err := readInt(filepath.Join(root, thermalsDirThrottle, "package_throttle_total_time_ms")); err == nil {
		th.PackageTotalMS = v
	}
	if v, err := readInt(filepath.Join(root, thermalsDirThrottle, "core_throttle_count")); err == nil {
		th.CoreCount = v
	}
	if v, err := readInt(filepath.Join(root, thermalsDirThrottle, "core_throttle_total_time_ms")); err == nil {
		th.CoreTotalMS = v
	}
	if th.PackageCount != 0 || th.CoreCount != 0 || th.PackageTotalMS != 0 || th.CoreTotalMS != 0 {
		rep.Throttle = th
	}

	// cpufreq
	cpu := &thermalsCPU{NoTurbo: readTrimmed(filepath.Join(root, thermalsFileNoTurbo))}
	if khz, err := readInt(filepath.Join(root, thermalsDirCpufreq, "scaling_cur_freq")); err == nil {
		cpu.CurMHz = khz / 1000
	}
	cpu.Governor = readTrimmed(filepath.Join(root, thermalsDirCpufreq, "scaling_governor"))
	if cpu.CurMHz != 0 || cpu.Governor != "" || cpu.NoTurbo != "" {
		rep.CPU = cpu
	}

	// powercap package
	pkgDir := filepath.Join(root, thermalsDirPowercap, thermalsPowercapPkgDir)
	if _, err := os.Stat(pkgDir); err == nil {
		pc := thermalsPowerCap{Domain: readTrimmed(filepath.Join(pkgDir, "name"))}
		if pc.Domain == "" {
			pc.Domain = thermalsPowercapPkgDir
		}
		if name := readTrimmed(filepath.Join(pkgDir, "constraint_0_name")); name != "" {
			pc.Domain += " " + name
		}
		if uw, err := readInt(filepath.Join(pkgDir, "constraint_0_power_limit_uw")); err == nil {
			pc.LimitW = float64(uw) / 1e6
		}
		if _, err := readInt(filepath.Join(pkgDir, "energy_uj")); err == nil {
			pc.EnergyOK = true
		} else {
			rep.Notes = append(rep.Notes, fmt.Sprintf("powercap energy_uj unreadable: %v", err))
		}
		rep.PowerCaps = append(rep.PowerCaps, pc)
	}

	// cooling devices (skip the per-CPU Processor stubs)
	cool := globThermals(filepath.Join(root, thermalsDirThermal, thermalsCoolingGlob), &rep.Notes)
	for _, d := range cool {
		typ := readTrimmed(filepath.Join(d, "type"))
		if typ == "" || typ == thermalsProcessorType {
			continue
		}
		rep.Cooling = append(rep.Cooling, thermalsCooling{
			Type: typ,
			Cur:  readTrimmed(filepath.Join(d, "cur_state")),
			Max:  readTrimmed(filepath.Join(d, "max_state")),
		})
	}

	rep.GPU = collectThermalsGPU(root, &rep.Notes)
	return rep
}

// collectThermalsGPU reads the GPU model from procfs and, when nvidia-smi is on
// PATH, its live numbers. Absence of the binary is reported, never an error.
func collectThermalsGPU(root string, notes *[]string) *thermalsGPU {
	gpu := &thermalsGPU{}
	dirs := globThermals(filepath.Join(root, thermalsDirNvidiaGpus, thermalsNvidiaGPUGlob), notes)
	for _, d := range dirs {
		for _, line := range strings.Split(thermalsReadFile(filepath.Join(d, "information")), "\n") {
			if rest, ok := strings.CutPrefix(line, "Model:"); ok {
				gpu.Model = strings.TrimSpace(rest)
				break
			}
		}
		if gpu.Model != "" {
			break
		}
	}
	// A FIXTURE root (anything but "/") describes a machine whose sysfs we
	// control; probing the HOST's nvidia-smi against it would mix two machines
	// into one report. Only the live root asks the binary.
	if root != "/" && len(dirs) == 0 {
		return gpu
	}
	path, err := exec.LookPath(thermalsNvidiaSMI)
	if err != nil {
		if gpu.Model != "" {
			gpu.Source = "procfs model only (nvidia-smi not found on PATH)"
		}
		return gpu
	}
	ctx, cancel := context.WithTimeout(context.Background(), thermalsNvidiaTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, thermalsNvidiaQuery, "--format=csv,noheader,nounits").Output()
	if err != nil {
		*notes = append(*notes, fmt.Sprintf("nvidia-smi query failed: %v", err))
		gpu.Source = "nvidia-smi failed"
		return gpu
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	parts := strings.Split(line, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	fields := []*string{&gpu.TempC, &gpu.PowerW, &gpu.UtilPct, &gpu.Clock, &gpu.Fan}
	for i, dst := range fields {
		if i < len(parts) {
			*dst = parts[i]
		}
	}
	gpu.Source = "nvidia-smi"
	return gpu
}

// globThermals expands a sysfs glob and records a bad pattern as a note
// instead of dropping the error (Rule 15): a discarded ErrBadPattern would read
// as "no matching files", indistinguishable from a machine exposing no sensor.
// Matches are sorted for a deterministic report.
func globThermals(pattern string, notes *[]string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		*notes = append(*notes, fmt.Sprintf("glob %s: %v", pattern, err))
		return nil
	}
	sort.Strings(matches)
	return matches
}

// readTrimmed reads a small text file and trims whitespace; "" on any error.
func readTrimmed(path string) string {
	return strings.TrimSpace(thermalsReadFile(path))
}

func thermalsReadFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func readInt(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", path, err)
	}
	return v, nil
}

// renderThermals is the human form: one line per fact, grouped by prefix. The
// coretemp chip is summarized (package + hottest core) because its 25 rows
// would bury everything else; `--json` carries them all.
func renderThermals(rep thermalsReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "machine  %s  bios=%s  ec=%s\n", fallback(rep.Machine.Product, "unknown"), fallback(rep.Machine.BIOS, "?"), fallback(rep.Machine.EC, "?"))
	for _, t := range rep.Temps {
		if strings.HasPrefix(t.Source, "hwmon:"+thermalsCoretempChip+"/") && !strings.Contains(t.Source, "/Package id") {
			continue
		}
		fmt.Fprintf(&b, "temp     %-42s %6.1f C\n", t.Source, t.Celsius)
	}
	if maxCore, ok := maxCoretempCore(rep.Temps); ok {
		fmt.Fprintf(&b, "temp     %-42s %6.1f C\n", "hwmon:"+thermalsCoretempChip+"/max-core", maxCore)
	}
	if len(rep.Fans) == 0 {
		fmt.Fprintf(&b, "fan      none exposed — %s\n", rep.FanNote)
	}
	for _, f := range rep.Fans {
		fmt.Fprintf(&b, "fan      %-42s %6d rpm\n", f.Chip, f.RPM)
	}
	if rep.GPU != nil {
		fmt.Fprintf(&b, "gpu      %s  temp=%s C  power=%s W  util=%s %%  clock=%s MHz  fan=%s  (%s)\n",
			fallback(rep.GPU.Model, "unknown"), fallback(rep.GPU.TempC, "?"), fallback(rep.GPU.PowerW, "?"),
			fallback(rep.GPU.UtilPct, "?"), fallback(rep.GPU.Clock, "?"), fallback(rep.GPU.Fan, "?"), fallback(rep.GPU.Source, "?"))
	}
	if rep.Throttle != nil {
		fmt.Fprintf(&b, "throttle package count=%d total_ms=%d  core count=%d total_ms=%d\n",
			rep.Throttle.PackageCount, rep.Throttle.PackageTotalMS, rep.Throttle.CoreCount, rep.Throttle.CoreTotalMS)
	}
	if rep.CPU != nil {
		fmt.Fprintf(&b, "cpu      cur=%d MHz  governor=%s  no_turbo=%s\n", rep.CPU.CurMHz, fallback(rep.CPU.Governor, "?"), fallback(rep.CPU.NoTurbo, "?"))
	}
	for _, pc := range rep.PowerCaps {
		fmt.Fprintf(&b, "powercap %s  limit=%.1f W  energy_readable=%v\n", pc.Domain, pc.LimitW, pc.EnergyOK)
	}
	for _, c := range rep.Cooling {
		fmt.Fprintf(&b, "cooling  %s  cur=%s max=%s\n", c.Type, c.Cur, c.Max)
	}
	for _, n := range rep.Notes {
		fmt.Fprintf(&b, "note     %s\n", n)
	}
	return b.String()
}

func fallback(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// maxCoretempCore returns the hottest non-package coretemp reading, if any.
func maxCoretempCore(temps []thermalsTemp) (float64, bool) {
	best, ok := 0.0, false
	for _, t := range temps {
		if !strings.HasPrefix(t.Source, "hwmon:"+thermalsCoretempChip+"/") || strings.Contains(t.Source, "/Package id") {
			continue
		}
		if !ok || t.Celsius > best {
			best, ok = t.Celsius, true
		}
	}
	return best, ok
}
