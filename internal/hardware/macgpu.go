package hardware

import (
	"strconv"
	"strings"
)

// MacGPU reads the GPU's name and core count from `system_profiler SPDisplaysDataType`; 0 cores when it
// names none. Without a chipset the name is the GPU's own heading, which is indented; the list's is not.
func MacGPU(displays string) (name string, cores int) {
	for line := range strings.Lines(displays) {
		key, value, found := strings.Cut(strings.TrimSpace(line), ":")
		value = strings.TrimSpace(value)
		switch {
		case key == "Chipset Model":
			name = value
		case key == "Total Number of Cores":
			if n, err := strconv.Atoi(value); err == nil {
				cores = n
			}
		case name == "" && found && value == "" && strings.HasPrefix(line, " "):
			name = key
		}
	}
	if name == "" {
		name = "Unknown macOS GPU"
	}
	return name, cores
}
