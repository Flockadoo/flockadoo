package hardware

import "testing"

func TestAMacsGPUNameAndCores(t *testing.T) {
	const list = "Graphics/Displays:\n\n"
	for _, tc := range []struct {
		what, displays, name string
		cores                int
	}{
		{"the chipset names it", list + "    Apple M4 GPU:\n\n      Chipset Model: Apple M4\n      Total Number of Cores: 10\n", "Apple M4", 10},
		{"without a chipset, its own heading does", list + "    Intel Iris:\n\n      Type: GPU\n      Displays:\n", "Intel Iris", 0},
		{"the list's heading does not", list, "Unknown macOS GPU", 0},
		{"a property does not", list + "      Type: GPU\n", "Unknown macOS GPU", 0},
		{"a line that is no heading does not", list + "    no displays found\n", "Unknown macOS GPU", 0},
		{"cores that are not a number are not counted", list + "      Chipset Model: Apple M4\n      Total Number of Cores: many\n", "Apple M4", 0},
		{"nothing listed", "", "Unknown macOS GPU", 0},
	} {
		if name, cores := MacGPU(tc.displays); name != tc.name || cores != tc.cores {
			t.Errorf("%s: %q with %d cores, want %q with %d", tc.what, name, cores, tc.name, tc.cores)
		}
	}
}
