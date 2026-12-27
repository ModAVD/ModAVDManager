package report

import (
	"bytes"
	"os"
	"regexp"
	"strings"
)

// Inspect the staged emulator log once, after selection and log budgets. A
// growing file can leave an incomplete last line in the copy. WHPX keeps its
// original whole-file match, including a marker in a partial line.
func emulatorLogErrors(path string, truncated bool) (denied bool, vulkan string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, ""
	}
	denied = whpxAccessDenied.Match(data)
	if truncated {
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	return denied, vulkanLogErrors(data)
}

// Guest kernel output sometimes runs into the next emulator message.
// Keep the first log level so nested examples are not treated as errors.
var vkAfterKernel = regexp.MustCompile(`^(?:<[0-7]>)?\[[ \t]*\d+\.\d+\].*?((?:ERROR|WARNING|INFO|DEBUG)[ \t]*\|.*)\z`)

// ModAVD/ModAVD#918 and #922 can both report one failed allocation, and
// retries may be rate-limited. Require the full message and matching result.
func vkMemoryError(code, result string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:ERROR[ \t]*\|[ \t]*)?(?:` +
		`vkAllocateMemory failed: ` + code + ` \(` + result + `\), guestSize=\d+, guestMemoryTypeIndex=\d+, ` +
		`hostSize=\d+, hostMemoryTypeIndex=\d+, hostPropertyFlags=0x[0-9a-f]+, hostHeapIndex=\d+, hostHeapSize=\d+` +
		`|allocExternalMemory: failed in vkAllocateMemory: ` + code + ` \(` + result + `\), allocationSize=\d+, memoryTypeIndex=\d+` +
		`|[a-zA-Z_]\w*: failed in vkAllocateMemory: ` + code + ` \[` + result + `\]` +
		`|[a-zA-Z_]\w*: vkAllocateMemory failed with ` + code +
		`|Vulkan OOM: source=(?:guest|external) result=` + result + ` requestBytes=\d+ memoryType=\d+)\z`)
}

const (
	vkHostMemory   = "VK_ERROR_OUT_OF_HOST_MEMORY"
	vkDeviceMemory = "VK_ERROR_OUT_OF_DEVICE_MEMORY"
)

var vkLogMarkers = [...]struct {
	code string
	line *regexp.Regexp
}{
	{vkHostMemory, vkMemoryError(vkHostMemory, "-1")},
	{vkDeviceMemory, vkMemoryError(vkDeviceMemory, "-2")},
	{"VK_ERROR_DEVICE_LOST", regexp.MustCompile(`^(?:ERROR[ \t]*\|[ \t]*Encountered device lost\.|` +
		`WARNING[ \t]*\|[ \t]*dispatchVkQueueSubmit failed: VK_ERROR_DEVICE_LOST \[-4\])\z`)},
}

// Keep only the kinds seen, never counts, raw messages or a conclusion about
// why an emulator exited (#921). bytes.Lines reuses the WHPX check's buffer.
func vulkanLogErrors(data []byte) string {
	var seen [len(vkLogMarkers)]bool
	for line := range bytes.Lines(data) {
		if len(line) > 512 {
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 && (line[0] == '[' || line[0] == '<') && bytes.ContainsRune(line, '|') {
			if match := vkAfterKernel.FindSubmatch(line); match != nil {
				line = match[1]
			}
		}
		if !bytes.HasPrefix(line, []byte("ERROR")) && !bytes.HasPrefix(line, []byte("WARNING")) &&
			!bytes.Contains(line, []byte("vkAllocateMemory")) && !bytes.HasPrefix(line, []byte("Vulkan OOM")) {
			continue
		}
		for i, marker := range vkLogMarkers {
			if !seen[i] && marker.line.Match(line) {
				seen[i] = true
			}
		}
	}
	var codes []string
	for i, marker := range vkLogMarkers {
		if seen[i] {
			codes = append(codes, marker.code)
		}
	}
	return strings.Join(codes, " ")
}
