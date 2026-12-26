package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type CommonStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

type BackupStorageStatus struct {
	CommonStatus          `json:",inline"`
	LastCheckedAt         *metav1.Time `json:"lastCheckedAt,omitempty"`
	LastSuccessfulCheckAt *metav1.Time `json:"lastSuccessfulCheckAt,omitempty"`
}

type Summary struct {
	Total    int32 `json:"total"`
	Passed   int32 `json:"passed"`
	Failed   int32 `json:"failed"`
	Warnings int32 `json:"warnings"`
	Skipped  int32 `json:"skipped"`
}

type Result struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type Statistics struct {
	Schemas           int64 `json:"schemas"`
	Tables            int64 `json:"tables"`
	Views             int64 `json:"views"`
	Indexes           int64 `json:"indexes"`
	Sequences         int64 `json:"sequences"`
	DatabaseSizeBytes int64 `json:"databaseSizeBytes"`
}

type SourceInfo struct {
	Engine         string       `json:"engine"`
	Version        string       `json:"version"`
	MajorVersion   string       `json:"majorVersion,omitempty"`
	Role           string       `json:"role,omitempty"`
	LastDetectedAt *metav1.Time `json:"lastDetectedAt,omitempty"`
}

type Artifact struct {
	URI         string `json:"uri,omitempty"`
	VersionID   string `json:"versionId,omitempty"`
	SizeBytes   int64  `json:"sizeBytes,omitempty"`
	Format      string `json:"format,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Checksum    *Hash  `json:"checksum,omitempty"`
	ManifestURI string `json:"manifestURI,omitempty"`
}

type Hash struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

type Attempt struct {
	Name        string       `json:"name"`
	UID         string       `json:"uid,omitempty"`
	Phase       string       `json:"phase,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	CompletedAt *metav1.Time `json:"completedAt,omitempty"`
}

type Snapshot struct {
	Name            string       `json:"name,omitempty"`
	UID             string       `json:"uid,omitempty"`
	CreatedAt       *metav1.Time `json:"createdAt,omitempty"`
	CompletedAt     *metav1.Time `json:"completedAt,omitempty"`
	VerifiedAt      *metav1.Time `json:"verifiedAt,omitempty"`
	SizeBytes       int64        `json:"sizeBytes,omitempty"`
	Scope           string       `json:"scope,omitempty"`
	Verification    string       `json:"verification,omitempty"`
	RestoreDuration string       `json:"restoreDuration,omitempty"`
	Checks          *Summary     `json:"checks,omitempty"`
	Artifact        *Artifact    `json:"artifact,omitempty"`
}

type RetentionStatus struct {
	DryRun             bool             `json:"dryRun"`
	ObservedGeneration int64            `json:"observedGeneration"`
	CalculatedAt       metav1.Time      `json:"calculatedAt"`
	TotalBackups       int64            `json:"totalBackups"`
	RetainedBackups    int64            `json:"retainedBackups"`
	ProtectedBackups   int64            `json:"protectedBackups"`
	DeletionCandidates int64            `json:"deletionCandidates"`
	ReclaimableBytes   int64            `json:"reclaimableBytes"`
	RetainedByRule     map[string]int64 `json:"retainedByRule,omitempty"`
	PlannedDeletes     int64            `json:"plannedDeletes"`
}

type BackupPolicyStatus struct {
	CommonStatus            `json:",inline"`
	Source                  *SourceInfo      `json:"source,omitempty"`
	LastBackupAttempt       *Attempt         `json:"lastBackupAttempt,omitempty"`
	LastSuccessfulBackup    *Snapshot        `json:"lastSuccessfulBackup,omitempty"`
	LastVerificationAttempt *Attempt         `json:"lastVerificationAttempt,omitempty"`
	LastVerifiedBackup      *Snapshot        `json:"lastVerifiedBackup,omitempty"`
	NextBackupTime          *metav1.Time     `json:"nextBackupTime,omitempty"`
	NextVerificationTime    *metav1.Time     `json:"nextVerificationTime,omitempty"`
	Retention               *RetentionStatus `json:"retention,omitempty"`
	AgeSource               string           `json:"ageSource,omitempty"`
	LastModified            *metav1.Time     `json:"lastModified,omitempty"`
}

type OperationStatus struct {
	PolicyUID    string `json:"policyUID,omitempty"`
	BackupUID    string `json:"backupUID,omitempty"`
	CommonStatus `json:",inline"`
	Phase        string       `json:"phase,omitempty"`
	Stage        string       `json:"stage,omitempty"`
	StartedAt    *metav1.Time `json:"startedAt,omitempty"`
	CompletedAt  *metav1.Time `json:"completedAt,omitempty"`
	Attempt      int32        `json:"attempt,omitempty"`
	JobRef       string       `json:"jobRef,omitempty"`
	NextRetryAt  *metav1.Time `json:"nextRetryAt,omitempty"`
}

type BackupVerification struct {
	Phase string `json:"phase"`
	Ref   string `json:"ref,omitempty"`
}

type BackupStatus struct {
	OperationStatus `json:",inline"`
	Engine          *SourceInfo         `json:"engine,omitempty"`
	Artifact        *Artifact           `json:"artifact,omitempty"`
	Verification    *BackupVerification `json:"verification,omitempty"`
}

type VerificationStatus struct {
	RulesDigest      string       `json:"rulesDigest,omitempty"`
	RunnerProfile    string       `json:"runnerProfile,omitempty"`
	Truncated        bool         `json:"truncated,omitempty"`
	LastModified     *metav1.Time `json:"lastModified,omitempty"`
	OperationStatus  `json:",inline"`
	Scope            string      `json:"scope,omitempty"`
	DownloadDuration string      `json:"downloadDuration,omitempty"`
	RestoreDuration  string      `json:"restoreDuration,omitempty"`
	ChecksDuration   string      `json:"checksDuration,omitempty"`
	Checksum         string      `json:"checksum,omitempty"`
	Results          []Result    `json:"results,omitempty"`
	Summary          *Summary    `json:"summary,omitempty"`
	Statistics       *Statistics `json:"statistics,omitempty"`
	Artifact         *Artifact   `json:"artifact,omitempty"`
}

type RestoreStatus struct {
	OperationStatus `json:",inline"`
	ResolvedBackup  *Snapshot `json:"resolvedBackup,omitempty"`
	RestoreDuration string    `json:"restoreDuration,omitempty"`
}
