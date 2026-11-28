package diskimages2

import (
	"fmt"

	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	di2 "github.com/tmc/apple/private/diskimages2"
	"github.com/tmc/apple/x/diskimages"
)

// RetrieveInfo returns metadata about a disk image file using DIImageInfoParams.
// The returned ImageInfo.Raw contains the NSDictionary keys as strings.
func RetrieveInfo(path string) (*ImageInfo, error) {
	if err := ensureLoaded(); err != nil {
		return nil, err
	}

	url := foundation.NewURLFileURLWithPath(path)

	params, err := di2.NewDIImageInfoParamsWithURLError(url)
	if err != nil {
		return nil, fmt.Errorf("diskimages2: init info params: %w", err)
	}
	if params.ID == 0 {
		return nil, fmt.Errorf("diskimages2: DIImageInfoParams init failed")
	}

	if _, err := params.RetrieveWithError(); err != nil {
		return nil, fmt.Errorf("diskimages2: retrieve info: %w", err)
	}

	dictIface := params.ImageInfo()
	info := &ImageInfo{Raw: make(map[string]string)}
	if dictIface != nil && dictIface.GetID() != 0 {
		dict := foundation.NSDictionaryFromID(dictIface.GetID())
		keys := dict.AllKeys()
		for _, key := range keys {
			val := dict.ObjectForKey(key)
			if val == nil {
				continue
			}
			keyStr := foundation.NSStringFromID(key.GetID()).String()
			valStr := foundation.NSStringFromID(
				objc.Send[objc.ID](val.GetID(), objc.Sel("description")),
			).String()
			info.Raw[keyStr] = valStr
		}
	}
	return info, nil
}

// ListAttached returns info about all currently attached disk images via
// github.com/tmc/apple/x/diskimages.
func ListAttached() ([]AttachedDeviceInfo, error) {
	if err := ensureLoaded(); err != nil {
		return nil, err
	}
	devices, err := diskimages.ListAttached()
	if err != nil {
		return nil, fmt.Errorf("diskimages2: list attached: %w", err)
	}
	result := make([]AttachedDeviceInfo, 0, len(devices))
	for _, d := range devices {
		result = append(result, AttachedDeviceInfo{
			BSDName:   d.BSDName,
			ImageURL:  d.ImagePath,
			MediaSize: d.MediaSize,
		})
	}
	return result, nil
}
