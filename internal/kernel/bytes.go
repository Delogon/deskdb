package kernel

import "fmt"

// HumanBytes writes a size with a binary unit and one decimal, such as
// "1.5 GiB". Sizes below 1 KiB are written in whole bytes ("512 B").
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
