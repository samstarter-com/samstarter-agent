package inventory

import "samstarter-agent/internal/agentapi"

const (
	SoftwareAdded   = 1
	SoftwareRemoved = 2
)

type softwareKey struct {
	name             string
	version          string
	installDate      string
	systemComponent  string
	windowsInstaller string
	releaseType      string
	publisher        string
	hasPublisher     bool
}

func keyForSoftware(software agentapi.Software) softwareKey {
	key := softwareKey{
		name:             software.Name,
		version:          software.Version,
		installDate:      software.InstallDate,
		systemComponent:  software.SystemComponent,
		windowsInstaller: software.WindowsInstaller,
		releaseType:      software.ReleaseType,
	}
	if software.Publisher != nil {
		key.hasPublisher = true
		key.publisher = software.Publisher.Name
	}
	return key
}

func SoftwareChanges(previous, current []agentapi.Software) []agentapi.SoftwareChange {
	previousKeys := make(map[softwareKey]bool, len(previous))
	currentKeys := make(map[softwareKey]bool, len(current))
	for _, software := range previous {
		previousKeys[keyForSoftware(software)] = true
	}
	for _, software := range current {
		currentKeys[keyForSoftware(software)] = true
	}

	var changes []agentapi.SoftwareChange
	for _, software := range current {
		key := keyForSoftware(software)
		if !previousKeys[key] && currentKeys[key] {
			changes = append(changes, agentapi.SoftwareChange{Software: software, Status: SoftwareAdded})
			currentKeys[key] = false
		}
	}
	for _, software := range previous {
		key := keyForSoftware(software)
		if !currentKeys[key] && previousKeys[key] {
			changes = append(changes, agentapi.SoftwareChange{Software: software, Status: SoftwareRemoved})
			previousKeys[key] = false
		}
	}
	return changes
}
