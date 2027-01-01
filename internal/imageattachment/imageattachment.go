package imageattachment

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/internal/imageutil"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providerregistry"
	_ "golang.org/x/image/webp"
)

const (
	DefaultMaxSourceBytes = int64(5 * 1024 * 1024)
	MaxSourceBytes        = int64(25 * 1024 * 1024)
)

type Policy struct {
	Extensions      []string
	MIMETypes       map[string]bool
	MaxSourceBytes  int64
	MaxSide         int
	MaxPatches      int
	MaxRawBytes     int
	OutputMediaType string
	FlattenAlpha    string
	QualitySteps    []int
	ResizePercent   int
}

func PolicyFromDeclaration(value *manifest.ImagePolicy) (Policy, bool) {
	if value == nil {
		return Policy{}, false
	}
	policy := Policy{
		MIMETypes:      make(map[string]bool, len(value.AcceptedMediaTypes)),
		MaxSourceBytes: value.MaxSourceBytes, MaxSide: value.MaxSidePixels,
		MaxPatches: value.MaxPatches, MaxRawBytes: int(value.MaxOutputBytes),
		OutputMediaType: value.OutputMediaType, FlattenAlpha: value.FlattenAlpha,
		QualitySteps: append([]int(nil), value.QualitySteps...), ResizePercent: value.ResizePercent,
	}
	for _, mediaType := range value.AcceptedMediaTypes {
		policy.MIMETypes[mediaType] = true
		policy.Extensions = append(policy.Extensions, extensionsForMediaType(mediaType)...)
	}
	if len(policy.QualitySteps) == 0 {
		policy.QualitySteps = []int{85, 75, 65, 55, 45, 35, 25}
	}
	if policy.ResizePercent == 0 {
		policy.ResizePercent = 80
	}
	return policy, true
}

func PolicyFor(registration providerregistry.Registration) (Policy, bool) {
	return PolicyFromDeclaration(registration.Images)
}

func ChatPolicy(declared *Policy) Policy {
	policy := Policy{
		MIMETypes:      map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true},
		MaxSourceBytes: MaxSourceBytes,
		MaxSide:        1920, MaxPatches: 2500, MaxRawBytes: 512 * 1024,
		OutputMediaType: "image/jpeg", FlattenAlpha: "white",
		QualitySteps: []int{85, 75, 65, 55, 45, 35, 25}, ResizePercent: 80,
	}
	if declared == nil {
		return policy
	}
	policy.MaxSourceBytes = declared.MaxSourceBytes
	policy.MIMETypes = declared.MIMETypes
	if declared.MaxSide > 0 {
		policy.MaxSide = min(policy.MaxSide, declared.MaxSide)
	}
	if declared.MaxPatches > 0 {
		policy.MaxPatches = min(policy.MaxPatches, declared.MaxPatches)
	}
	if declared.MaxRawBytes > 0 {
		policy.MaxRawBytes = min(policy.MaxRawBytes, declared.MaxRawBytes)
	}
	if !policy.MIMETypes["image/jpeg"] || declared.OutputMediaType != "" {
		policy.OutputMediaType = declared.OutputMediaType
		policy.FlattenAlpha = declared.FlattenAlpha
	}
	if len(declared.QualitySteps) > 0 {
		policy.QualitySteps = append([]int(nil), declared.QualitySteps...)
	}
	if declared.ResizePercent > 0 {
		policy.ResizePercent = declared.ResizePercent
	}
	return policy
}

func SourceLimitForPolicy(policy *Policy) int64 {
	if policy != nil {
		return policy.MaxSourceBytes
	}
	return DefaultMaxSourceBytes
}

func SourceLimitFor(registration providerregistry.Registration) int64 {
	policy, ok := PolicyFor(registration)
	if !ok {
		return SourceLimitForPolicy(nil)
	}
	return SourceLimitForPolicy(&policy)
}

func ExtensionsForPolicy(policy *Policy) []string {
	if policy != nil {
		return append([]string(nil), policy.Extensions...)
	}
	return []string{".jpeg", ".jpg", ".png"}
}

func ExtensionsFor(registration providerregistry.Registration) []string {
	policy, ok := PolicyFor(registration)
	if !ok {
		return ExtensionsForPolicy(nil)
	}
	return ExtensionsForPolicy(&policy)
}

func NormalizeAll(registration providerregistry.Registration, attachments []message.Attachment) ([]message.Attachment, error) {
	policy, ok := PolicyFor(registration)
	if !ok {
		return attachments, nil
	}
	return NormalizeAllWithPolicy(&policy, attachments)
}

func NormalizeAllWithPolicy(policy *Policy, attachments []message.Attachment) ([]message.Attachment, error) {
	if policy == nil {
		return attachments, nil
	}
	result := make([]message.Attachment, len(attachments))
	for index, attachment := range attachments {
		normalized, err := Normalize(*policy, attachment)
		if err != nil {
			return nil, fmt.Errorf("prepare image %q: %w", attachment.FileName, err)
		}
		result[index] = normalized
	}
	return result, nil
}

func Normalize(policy Policy, attachment message.Attachment) (message.Attachment, error) {
	if !attachment.IsImage() {
		return attachment, nil
	}
	if int64(len(attachment.Content)) > policy.MaxSourceBytes {
		return message.Attachment{}, fmt.Errorf("image exceeds the declared source limit of %d bytes", policy.MaxSourceBytes)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(attachment.Content))
	if err != nil {
		return message.Attachment{}, fmt.Errorf("decode image metadata: %w", err)
	}
	mimeType := mimeForFormat(format)
	if !policy.MIMETypes[mimeType] {
		return message.Attachment{}, fmt.Errorf("image format %q is not supported by this provider", format)
	}
	attachment.MimeType = mimeType
	needsResize := policy.MaxSide > 0 && max(config.Width, config.Height) > policy.MaxSide
	needsPatchResize := policy.MaxPatches > 0 && patchCount(config.Width, config.Height) > policy.MaxPatches
	needsCompression := policy.MaxRawBytes > 0 && len(attachment.Content) > policy.MaxRawBytes
	needsConversion := policy.OutputMediaType != "" && mimeType != policy.OutputMediaType
	needsAlphaFlatten := policy.FlattenAlpha != "" && policy.FlattenAlpha != "none"
	if !needsResize && !needsPatchResize && !needsCompression && !needsConversion && !needsAlphaFlatten {
		attachment.MimeType = mimeType
		return attachment, nil
	}

	decoded, _, err := image.Decode(bytes.NewReader(attachment.Content))
	if err != nil {
		return message.Attachment{}, fmt.Errorf("decode image: %w", err)
	}
	width, height := targetDimensions(config.Width, config.Height, policy)
	if width != config.Width || height != config.Height {
		decoded = imageutil.Downscale(decoded, width, height)
	}
	return encodeWithinPolicy(attachment, decoded, policy)
}

func targetDimensions(width, height int, policy Policy) (int, int) {
	scale := 1.0
	if policy.MaxSide > 0 && max(width, height) > policy.MaxSide {
		scale = min(scale, float64(policy.MaxSide)/float64(max(width, height)))
	}
	if policy.MaxPatches > 0 {
		patches := patchCount(width, height)
		if patches > policy.MaxPatches {
			scale = min(scale, math.Sqrt(float64(policy.MaxPatches)/float64(patches)))
		}
	}
	targetWidth := max(1, int(math.Floor(float64(width)*scale)))
	targetHeight := max(1, int(math.Floor(float64(height)*scale)))
	for policy.MaxPatches > 0 && patchCount(targetWidth, targetHeight) > policy.MaxPatches {
		targetWidth = max(1, targetWidth*99/100)
		targetHeight = max(1, targetHeight*99/100)
	}
	return targetWidth, targetHeight
}

func patchCount(width, height int) int {
	return ((width + 31) / 32) * ((height + 31) / 32)
}

func encodeWithinPolicy(attachment message.Attachment, value image.Image, policy Policy) (message.Attachment, error) {
	if policy.FlattenAlpha != "" && policy.FlattenAlpha != "none" {
		value = flattenAlpha(value, policy.FlattenAlpha)
	}
	outputMediaType, err := encodableOutputMediaType(value, policy)
	if err != nil {
		return message.Attachment{}, err
	}
	if outputMediaType == "image/jpeg" {
		current := value
		for {
			input := jpegInput(current)
			var output bytes.Buffer
			for _, quality := range policy.QualitySteps {
				output.Reset()
				if err := jpeg.Encode(&output, input, &jpeg.Options{Quality: quality}); err != nil {
					return message.Attachment{}, err
				}
				if policy.MaxRawBytes == 0 || output.Len() <= policy.MaxRawBytes {
					attachment.Content = output.Bytes()
					attachment.MimeType = "image/jpeg"
					attachment.FileName = replaceExtension(attachment.FileName, ".jpg")
					return attachment, nil
				}
			}
			bounds := current.Bounds()
			if bounds.Dx() <= 1 && bounds.Dy() <= 1 {
				break
			}
			current = imageutil.Downscale(current, max(1, bounds.Dx()*policy.ResizePercent/100), max(1, bounds.Dy()*policy.ResizePercent/100))
		}
	} else {
		current := value
		for {
			var output bytes.Buffer
			if err := png.Encode(&output, current); err != nil {
				return message.Attachment{}, err
			}
			if policy.MaxRawBytes == 0 || output.Len() <= policy.MaxRawBytes {
				attachment.Content = output.Bytes()
				attachment.MimeType = "image/png"
				attachment.FileName = replaceExtension(attachment.FileName, ".png")
				return attachment, nil
			}
			bounds := current.Bounds()
			if bounds.Dx() <= 1 && bounds.Dy() <= 1 {
				break
			}
			current = imageutil.Downscale(current, max(1, bounds.Dx()*policy.ResizePercent/100), max(1, bounds.Dy()*policy.ResizePercent/100))
		}
	}
	return message.Attachment{}, fmt.Errorf("image cannot be reduced below the provider payload limit")
}

func encodableOutputMediaType(value image.Image, policy Policy) (string, error) {
	if policy.OutputMediaType != "" {
		if !policy.MIMETypes[policy.OutputMediaType] {
			return "", fmt.Errorf("image output media type %q is not accepted by this provider", policy.OutputMediaType)
		}
		switch policy.OutputMediaType {
		case "image/jpeg", "image/png":
			return policy.OutputMediaType, nil
		default:
			return "", fmt.Errorf("image output media type %q is not encodable", policy.OutputMediaType)
		}
	}
	if isOpaque(value) && policy.MIMETypes["image/jpeg"] {
		return "image/jpeg", nil
	}
	if policy.MIMETypes["image/png"] {
		return "image/png", nil
	}
	if policy.MIMETypes["image/jpeg"] {
		return "image/jpeg", nil
	}
	return "", fmt.Errorf("image policy has no accepted output media type supported by the core encoder")
}

func mimeForFormat(format string) string {
	switch strings.ToLower(format) {
	case "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	default:
		return ""
	}
}

// JPEG's generic encoder boxes every NRGBA pixel. Its RGBA fast path reads
// the same premultiplied RGB bytes. Keep the original for any further resize.
func jpegInput(value image.Image) image.Image {
	p, ok := value.(*image.NRGBA)
	if !ok {
		return value
	}
	if p.Opaque() {
		return opaqueRGBA(p)
	}
	out := image.NewRGBA(p.Rect)
	for y := p.Rect.Min.Y; y < p.Rect.Max.Y; y++ {
		for x := p.Rect.Min.X; x < p.Rect.Max.X; x++ {
			out.SetRGBA64(x, y, p.RGBA64At(x, y))
		}
	}
	return out
}

// At full alpha the two layouts are identical. Encoders only read the view.
func opaqueRGBA(p *image.NRGBA) *image.RGBA {
	return &image.RGBA{Pix: p.Pix, Stride: p.Stride, Rect: p.Rect}
}

func flattenAlpha(value image.Image, mode string) image.Image {
	switch p := value.(type) {
	case *image.NRGBA:
		if p.Opaque() {
			return opaqueRGBA(p)
		}
	case *image.RGBA:
		if p.Opaque() {
			return p
		}
	}
	background := color.White
	if mode == "black" {
		background = color.Black
	}
	bounds := value.Bounds()
	flattened := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(flattened, flattened.Bounds(), &image.Uniform{C: background}, image.Point{}, draw.Src)
	draw.Draw(flattened, flattened.Bounds(), value, bounds.Min, draw.Over)
	return flattened
}

func extensionsForMediaType(mediaType string) []string {
	switch mediaType {
	case "image/gif":
		return []string{".gif"}
	case "image/jpeg":
		return []string{".jpeg", ".jpg"}
	case "image/png":
		return []string{".png"}
	case "image/webp":
		return []string{".webp"}
	default:
		return nil
	}
}

func isOpaque(value image.Image) bool {
	if opaque, ok := value.(interface{ Opaque() bool }); ok {
		return opaque.Opaque()
	}
	return false
}

func replaceExtension(name, extension string) string {
	current := filepath.Ext(name)
	if current == "" {
		return name + extension
	}
	return strings.TrimSuffix(name, current) + extension
}
