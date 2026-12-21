package main

// thermals_test.go — the report contract.
//
// Three facts, each a way the surface can rot silently:
//
//	1. a FIXTURE tree is read the way a real machine is: a temp file in a zone
//	   is a Celsius number, a `fan*_input` is an RPM, and a chip that exposes
//	   NO fan produces the explicit "none exposed" note rather than an empty
//	   list or a fabricated zero;
//	2. an UNREADABLE source is reported as a note — never silently treated as a
//	   reading of zero (Rule 15);
//	3. `renderThermals` prints every section it has, with the coretemp chip
//	   collapsed to package + hottest core so its 25 rows do not bury the rest.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFixture writes content at root/rel, creating parent directories.
func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

// thermalsFixture builds a minimal machine under root: one thermal zone, one
// coretemp chip with two cores, one chip with a fan, a throttle counter, a
// cpufreq state, a powercap limit and one cooling device.
func thermalsFixture(t *testing.T, root string) {
	t.Helper()
	writeFixture(t, root, "sys/class/dmi/id/product_name", "TestBook\n")
	writeFixture(t, root, "sys/class/dmi/id/bios_version", "1.0\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/type", "TCPU\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/temp", "86500\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device0/type", "Processor\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device0/cur_state", "0\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device0/max_state", "10\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device1/type", "TCC Offset\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device1/cur_state", "13\n")
	writeFixture(t, root, "sys/class/thermal/cooling_device1/max_state", "63\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/name", "coretemp\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp1_label", "Package id 0\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp1_input", "74000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp2_label", "Core 0\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp2_input", "71000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp3_label", "Core 1\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp3_input", "73000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/name", "thinkpad\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/fan1_input", "3200\n")
	writeFixture(t, root, "sys/devices/system/cpu/cpu0/thermal_throttle/package_throttle_count", "5\n")
	writeFixture(t, root, "sys/devices/system/cpu/cpu0/thermal_throttle/package_throttle_total_time_ms", "120\n")
	writeFixture(t, root, "sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq", "4200000\n")
	writeFixture(t, root, "sys/devices/system/cpu/cpu0/cpufreq/scaling_governor", "powersave\n")
	writeFixture(t, root, "sys/devices/system/cpu/intel_pstate/no_turbo", "0\n")
	writeFixture(t, root, "sys/class/powercap/intel-rapl:0/name", "package-0\n")
	writeFixture(t, root, "sys/class/powercap/intel-rapl:0/constraint_0_name", "long_term\n")
	writeFixture(t, root, "sys/class/powercap/intel-rapl:0/constraint_0_power_limit_uw", "200000000\n")
}

// TestThermalsReadsAFixtureTree is the reader contract.
func TestThermalsReadsAFixtureTree(t *testing.T) {
	root := t.TempDir()
	thermalsFixture(t, root)
	rep := collectThermals(root)

	if rep.Machine.Product != "TestBook" || rep.Machine.EC != "" {
		t.Errorf("machine = %+v, want Product=TestBook and empty EC (nothing to read)", rep.Machine)
	}
	// 1 thermal zone + 3 coretemp readings = 4 temperatures.
	if len(rep.Temps) != 4 {
		t.Fatalf("got %d temperatures, want 4: %+v", len(rep.Temps), rep.Temps)
	}
	// The fan the kernel exposes is read as RPM; the Processor cooling stub is
	// dropped and the TCC Offset device kept.
	if len(rep.Fans) != 1 || rep.Fans[0].RPM != 3200 {
		t.Errorf("fans = %+v, want one entry at 3200 rpm", rep.Fans)
	}
	if rep.FanNote != "" {
		t.Errorf("fan_note %q set even though hwmon exposed a fan", rep.FanNote)
	}
	if len(rep.Cooling) != 1 || rep.Cooling[0].Type != "TCC Offset" {
		t.Errorf("cooling = %+v, want only TCC Offset", rep.Cooling)
	}
	if rep.Throttle == nil || rep.Throttle.PackageCount != 5 || rep.Throttle.PackageTotalMS != 120 {
		t.Errorf("throttle = %+v, want package count=5 total_ms=120", rep.Throttle)
	}
	if rep.CPU == nil || rep.CPU.CurMHz != 4200 || rep.CPU.Governor != "powersave" || rep.CPU.NoTurbo != "0" {
		t.Errorf("cpu = %+v", rep.CPU)
	}
	if len(rep.PowerCaps) != 1 || rep.PowerCaps[0].LimitW != 200 || rep.PowerCaps[0].EnergyOK {
		t.Errorf("powercap = %+v, want limit 200 W and energy_readable=false (fixture has no energy_uj)", rep.PowerCaps)
	}
	foundNote := false
	for _, n := range rep.Notes {
		if strings.Contains(n, "energy_uj") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Errorf("an unreadable energy_uj produced no note (Rule 15): %v", rep.Notes)
	}
}

// TestThermalsSaysWhenNoFanIsExposed is the honest half: a machine whose EC
// owns the fans has NO hwmon fan sensor, and the report must say so instead of
// letting an empty list look like "not measured".
func TestThermalsSaysWhenNoFanIsExposed(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/type", "TCPU\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/temp", "50000\n")
	rep := collectThermals(root)
	if len(rep.Fans) != 0 {
		t.Fatalf("fans = %+v, want none", rep.Fans)
	}
	if !strings.Contains(rep.FanNote, "no fan RPM/PWM sensor exposed") {
		t.Errorf("fan_note = %q — an empty fan list must carry the explicit reason", rep.FanNote)
	}
	rendered := renderThermals(rep)
	if !strings.Contains(rendered, "fan      none exposed") {
		t.Errorf("the render does not print the fan line:\n%s", rendered)
	}
}

// TestThermalsRenderCollapsesCoretemp is the rendering contract: the coretemp
// chip is collapsed to package + hottest core.
func TestThermalsRenderCollapsesCoretemp(t *testing.T) {
	root := t.TempDir()
	thermalsFixture(t, root)
	rendered := renderThermals(collectThermals(root))
	if strings.Contains(rendered, "hwmon:coretemp/Core 0") || strings.Contains(rendered, "hwmon:coretemp/Core 1") {
		t.Errorf("the per-core coretemp rows leaked into the human render:\n%s", rendered)
	}
	for _, want := range []string{
		"hwmon:coretemp/Package id 0",
		"hwmon:coretemp/max-core",
		"fan1",
		"throttle package count=5",
		"powercap package-0 long_term  limit=200.0 W",
		"cooling  TCC Offset  cur=13 max=63",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("render missing %q:\n%s", want, rendered)
		}
	}
}

// TestThermalsUsageIsSelfContained pins the page: it must name the --json flag
// and the honest fan statement.
func TestThermalsUsageIsSelfContained(t *testing.T) {
	for _, want := range []string{thermalsJSONFlag, thermalsHelpShort, "fan*_input", "never touches EC registers"} {
		if !strings.Contains(thermalsUsage, want) {
			t.Errorf("thermalsUsage does not mention %q", want)
		}
	}
}

// TestThermalsGlobErrorIsRecordedAsANote pins Rule 15 on the glob leg: a bad
// pattern must be recorded in the notes, never dropped to look like "no
// sensors on this machine".
func TestThermalsGlobErrorIsRecordedAsANote(t *testing.T) {
	var notes []string
	got := globThermals(filepath.Join(t.TempDir(), "["), &notes)
	if len(got) != 0 {
		t.Errorf("globThermals on a bad pattern returned %v, want none", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "glob ") {
		t.Errorf("notes = %v, want one glob error note", notes)
	}
}
