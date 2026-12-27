package config

// HasAdmittedSecondaryOwner reports whether principal is an admitted secondary
// owner of this multi-owner client-authority workspace.
func (s *ConfigStore) HasAdmittedSecondaryOwner(principal string) bool {
	if s == nil || principal == "" {
		return false
	}
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.clientRuntime != nil && s.clientRuntime.authority.AllowSecondaryOwners && s.clientRuntime.secondaryOwners[principal] != nil
}

// WithRemoteAuthorityAdmission atomically checks an accepted client authority
// and admits a short, non-blocking claim mutation. Runtime publication takes
// the same lock, so an old tuple cannot acquire a new claim after replacement.
// admit must not call back into ConfigStore or perform IO.
func (s *ConfigStore) WithRemoteAuthorityAdmission(expected RemoteAuthority, admit func() error) error {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	if err := s.RuntimeRevocation(); err != nil {
		return err
	}
	if s.clientRuntime == nil {
		return ErrRemoteRuntimeRevision
	}
	current := s.clientRuntime.authority
	principalAdmitted := current.Principal == expected.Principal ||
		(current.AllowSecondaryOwners && expected.Principal != "" && s.clientRuntime.secondaryOwners[expected.Principal] != nil)
	if current.Mode != expected.Mode || !principalAdmitted || current.Revision != expected.Revision || current.Digest != expected.Digest {
		return ErrRemoteRuntimeRevision
	}
	return admit()
}
