package inventory

import (
	"testing"

	"samstarter-agent/internal/agentapi"
)

func TestSoftwareChanges(t *testing.T) {
	oldSoftware := agentapi.Software{Name: "Old"}
	newSoftware := agentapi.Software{Name: "New"}
	unchanged := agentapi.Software{Name: "Unchanged"}
	changes := SoftwareChanges(
		[]agentapi.Software{oldSoftware, oldSoftware, unchanged},
		[]agentapi.Software{newSoftware, newSoftware, unchanged},
	)
	if len(changes) != 2 || changes[0].Software.Name != "New" || changes[0].Status != SoftwareAdded || changes[1].Software.Name != "Old" || changes[1].Status != SoftwareRemoved {
		t.Fatalf("unexpected software changes: %+v", changes)
	}
}

func TestSoftwareChangesRecognizesPublisherChanges(t *testing.T) {
	previous := []agentapi.Software{{Name: "Example", Publisher: &agentapi.Publisher{Name: "First"}}}
	current := []agentapi.Software{{Name: "Example", Publisher: &agentapi.Publisher{Name: "Second"}}}
	changes := SoftwareChanges(previous, current)
	if len(changes) != 2 || changes[0].Status != SoftwareAdded || changes[1].Status != SoftwareRemoved {
		t.Fatalf("expected a publisher change to be added and removed: %+v", changes)
	}
}
