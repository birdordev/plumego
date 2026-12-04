package provider

const MaxBareMetalChassis = 16
const MaxBareMetalChassisComponents = 512

type BareMetalChassisHealth struct {
	VerifiedChassis    int                         `json:"verified_chassis"`
	UnverifiedChassis  int                         `json:"unverified_chassis"`
	Fans               *BareMetalComponentHealth   `json:"fans,omitempty"`
	PowerSupplies      *BareMetalComponentHealth   `json:"power_supplies,omitempty"`
	TemperatureSensors *BareMetalTemperatureHealth `json:"temperature_sensors,omitempty"`
}

type BareMetalComponentHealth struct {
	ReportingChassis int `json:"reporting_chassis"`
	Count            int `json:"count"`
	Healthy          int `json:"healthy"`
	Warning          int `json:"warning"`
	Critical         int `json:"critical"`
}

type BareMetalTemperatureHealth struct {
	BareMetalComponentHealth
	Unclassified int  `json:"unclassified"`
	Measured     int  `json:"measured"`
	MaxCelsius   *int `json:"max_celsius,omitempty"`
}

func (c BareMetalChassisHealth) valid() bool {
	return c.VerifiedChassis >= 0 && c.VerifiedChassis <= MaxBareMetalChassis &&
		c.UnverifiedChassis >= 0 && c.UnverifiedChassis <= MaxBareMetalChassis-c.VerifiedChassis &&
		c.VerifiedChassis+c.UnverifiedChassis > 0 &&
		c.Fans.valid(c.VerifiedChassis) && c.PowerSupplies.valid(c.VerifiedChassis) &&
		c.TemperatureSensors.valid(c.VerifiedChassis)
}

func (t *BareMetalTemperatureHealth) valid(verifiedChassis int) bool {
	if t == nil {
		return true
	}
	if !t.BareMetalComponentHealth.valid(verifiedChassis) || t.Unclassified < 0 ||
		t.Unclassified > MaxBareMetalChassisComponents-t.Count || t.Measured < 0 || t.Measured > t.Count {
		return false
	}
	if t.MaxCelsius == nil {
		return t.Measured == 0
	}
	return t.Measured > 0 && *t.MaxCelsius >= -273 && *t.MaxCelsius <= 1000
}

func (c *BareMetalComponentHealth) valid(verifiedChassis int) bool {
	if c == nil {
		return true
	}
	if c.ReportingChassis <= 0 || c.ReportingChassis > verifiedChassis ||
		c.Count < 0 || c.Count > MaxBareMetalChassisComponents {
		return false
	}
	return c.Healthy >= 0 && c.Healthy <= c.Count &&
		c.Warning >= 0 && c.Warning <= c.Count-c.Healthy &&
		c.Critical >= 0 && c.Critical <= c.Count-c.Healthy-c.Warning
}
