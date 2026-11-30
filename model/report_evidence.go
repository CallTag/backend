package model

// StaffReport adds private incident metadata to reports shown in case detail.
type StaffReport struct {
	SpamReport
	OccurredOn   string `json:"occurred_on,omitempty"`
	HasEvidence  bool   `json:"has_evidence"`
	EvidenceHash string `json:"evidence_hash,omitempty"`
}
