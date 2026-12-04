package assets

import (
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

func bareMetalFirmwareCSVFields(details *provider.BareMetalDetails) []string {
	if details == nil || details.Firmware == nil {
		return []string{"", "", ""}
	}
	firmware := details.Firmware
	return []string{firmware.RedfishVersion, models.SafeCSVCell(firmware.BIOSVersion),
		models.SafeCSVCell(strings.Join(firmware.BMCFirmware, "; "))}
}
