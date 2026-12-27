package devices

// OpenPersistentStore saves a new identity even if the owner never links a peer.
// A later daemon must recognize attempts recorded under that identity.
func OpenPersistentStore(path string) (*Store, error) {
	s, err := OpenStore(path)
	if err != nil {
		return nil, err
	}
	if s.generatedID {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}
