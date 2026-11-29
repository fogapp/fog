package fed

import (
	"encoding/json"

	"gitea.lan/matthew/fog/internal/store"
)

// The people directory (people.directory): which of this household's people
// a paired household may see, told in the heartbeat. It is fog's — a name,
// a handle and an address that outlives a rename, and nothing else. An app
// that needs more of a person across households asks the
// same app there, over the connection fog introduced them for.

// PeopleUse is the people.directory grant's configuration: which of our
// people the peer sees — {"people": "members"} (or "all") for every active
// member, or a list of handles.
type PeopleUse struct {
	People json.RawMessage `json:"people,omitempty"`
}

// Allows fails closed: a grant whose people are missing, unreadable or
// anything but "members", "all" or a list shows nobody. Pairing writes
// {"people": "members"} explicitly, so a sound grant never reads empty.
func (u PeopleUse) Allows(handle string) bool {
	if len(u.People) == 0 {
		return false
	}
	var all string
	if json.Unmarshal(u.People, &all) == nil {
		return all == "all" || all == "members"
	}
	var list []string
	if json.Unmarshal(u.People, &list) == nil {
		for _, h := range list {
			if h == handle {
				return true
			}
		}
	}
	return false
}

// People is our directory as this peer may see it: the people its
// people.directory grant names, active members and operators only.
func (s *Service) People(peer *store.FedPeer) []DirectoryPerson {
	cfg, granted, _ := s.Store.FedCapabilityConfig(peer.ID, store.CapPeopleDirectory, store.DirGrant)
	if !granted {
		return nil
	}
	var use PeopleUse
	if json.Unmarshal([]byte(cfg), &use) != nil {
		return nil
	}
	list, err := s.Store.ListPeople()
	if err != nil {
		return nil
	}
	instance := s.InstanceID()
	out := []DirectoryPerson{}
	for _, p := range list {
		if p.Status != store.PersonStatusActive || !use.Allows(p.Handle) {
			continue
		}
		if p.Role != store.PersonRoleOperator && p.Role != store.PersonRoleMember {
			continue
		}
		dp := DirectoryPerson{Handle: p.Handle, DisplayName: p.DisplayName, Role: p.Role}
		if instance != "" && p.UID != "" {
			dp.Address = "person:" + instance + "/" + p.UID
		}
		out = append(out, dp)
	}
	return out
}

// PeerPeople decodes the directory a peer advertised.
func PeerPeople(peer *store.FedPeer) []DirectoryPerson {
	var out []DirectoryPerson
	if len(peer.People) > 0 {
		json.Unmarshal(peer.People, &out)
	}
	return out
}
