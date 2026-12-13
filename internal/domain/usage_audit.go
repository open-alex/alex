package domain

// RunAudit attributes an owner-visible run without exposing its transcript.
type RunAudit struct {
	RunID, Source, Project, ProjectID, Subject, SubjectID, SubjectKind string
	Tools                                                              int
}
