package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:MinLength=1
type Name string

// +kubebuilder:validation:Minimum=0
type Count int32

// +kubebuilder:validation:Pattern=`^(16|17|18)$`
type Major string

// +kubebuilder:validation:Pattern=`^[0-9a-fA-F]{64}$`
type Digest string

// +kubebuilder:validation:Pattern=`^[^.]+[.][^.]+$`
type QualifiedTable string

// +kubebuilder:validation:Pattern=`^([0-9]+(ms|s|m|h))+$`
// +kubebuilder:validation:XValidation:rule="duration(self)>duration('0s')"
type Duration string

// +kubebuilder:validation:MaxLength=1024
// +kubebuilder:validation:XValidation:rule="!self.startsWith('/') && !self.contains('//') && !self.split('/').exists(x,x=='..')"
type Prefix string

// +kubebuilder:validation:MinLength=1
// +kubebuilder:validation:MaxLength=1024
// +kubebuilder:validation:XValidation:rule="!self.startsWith('/') && !self.endsWith('/') && !self.contains('//') && !self.split('/').exists(x,x=='..' || x=='.')"
type RelativePath string

type SecretRef struct {
	Name Name `json:"name"`
}

type KeyRef struct {
	Name Name `json:"name"`
	Key  Name `json:"key,omitempty"`
}

type Credentials struct {
	Name        Name `json:"name"`
	UsernameKey Name `json:"usernameKey,omitempty"`
	PasswordKey Name `json:"passwordKey,omitempty"`
}

type ClientCert struct {
	Name    Name `json:"name"`
	CertKey Name `json:"certKey,omitempty"`
	KeyKey  Name `json:"keyKey,omitempty"`
}

type TLS struct {
	// +kubebuilder:validation:Enum=disable;require;verify-ca;verify-full
	Mode                string      `json:"mode,omitempty"`
	CASecretRef         *KeyRef     `json:"caSecretRef,omitempty"`
	ClientCertSecretRef *ClientCert `json:"clientCertSecretRef,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.urlSecretRef),has(self.secretRef),has(self.username)].filter(x,x).size()==1"
// +kubebuilder:validation:XValidation:rule="!has(self.username) || (has(self.ssl) && has(self.ssl.clientCertSecretRef))"
type Auth struct {
	URLSecretRef *KeyRef      `json:"urlSecretRef,omitempty"`
	SecretRef    *Credentials `json:"secretRef,omitempty"`
	Username     Name         `json:"username,omitempty"`
	SSL          *TLS         `json:"ssl,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.auth.urlSecretRef) ? (!has(self.host) && !has(self.database) && !has(self.port)) : (has(self.host) && has(self.database))"
type Connection struct {
	Host Name `json:"host,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port           *int32   `json:"port,omitempty"`
	Database       Name     `json:"database,omitempty"`
	Auth           Auth     `json:"auth"`
	ConnectTimeout Duration `json:"connectTimeout,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.algorithm) || self.algorithm!='none' || !has(self.level)"
// +kubebuilder:validation:XValidation:rule="!has(self.level) || ((!has(self.algorithm) || self.algorithm=='zstd') ? (self.level>=-131072 && self.level<=22) : (self.algorithm=='gzip' ? (self.level==-1 || (self.level>=1 && self.level<=9)) : (self.level>=0 && self.level<=12)))",message="invalid compression level for algorithm"
type Compression struct {
	// +kubebuilder:validation:Enum=zstd;gzip;lz4;none
	Algorithm string `json:"algorithm,omitempty"`
	Level     *int32 `json:"level,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.includeSchemas) || !has(self.excludeSchemas)"
type DumpOptions struct {
	Compression      *Compression `json:"compression,omitempty"`
	IncludeSchemas   []string     `json:"includeSchemas,omitempty"`
	ExcludeSchemas   []string     `json:"excludeSchemas,omitempty"`
	ExcludeTables    []string     `json:"excludeTables,omitempty"`
	ExcludeTableData []string     `json:"excludeTableData,omitempty"`
	LockWaitTimeout  Duration     `json:"lockWaitTimeout,omitempty"`
}

type Postgres struct {
	Connection `json:",inline"`
	Version    Major        `json:"version,omitempty"`
	Options    *DumpOptions `json:"options,omitempty"`
}

type Role struct {
	RoleARN     Name   `json:"roleArn"`
	ExternalID  string `json:"externalId,omitempty"`
	SessionName string `json:"sessionName,omitempty"`
}

type StorageTLS struct {
	CASecretRef *KeyRef `json:"caSecretRef,omitempty"`
}

type Identity struct {
}

// +kubebuilder:validation:XValidation:rule="!has(self.secretRef) || !has(self.workloadIdentity)"
type StorageAuth struct {
	SecretRef        *SecretRef  `json:"secretRef,omitempty"`
	WorkloadIdentity *Identity   `json:"workloadIdentity,omitempty"`
	AssumeRole       *Role       `json:"assumeRole,omitempty"`
	SSL              *StorageTLS `json:"ssl,omitempty"`
}

type S3 struct {
	Bucket Name `json:"bucket"`
	Region Name `json:"region"`
	// +kubebuilder:validation:Pattern=`^https://.+`
	Endpoint       string       `json:"endpoint,omitempty"`
	ForcePathStyle bool         `json:"forcePathStyle,omitempty"`
	Auth           *StorageAuth `json:"auth,omitempty"`
}

type StorageS3 struct {
	S3     `json:",inline"`
	Prefix Prefix `json:"prefix,omitempty"`
}

type BackupStorageSpec struct {
	S3 StorageS3 `json:"s3"`
	// +kubebuilder:default=ReadWrite
	// +kubebuilder:validation:Enum=ReadOnly;ReadWrite
	AccessMode string `json:"accessMode,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.ref)!=has(self.s3)"
type Storage struct {
	Ref    Name   `json:"ref,omitempty"`
	S3     *S3    `json:"s3,omitempty"`
	Prefix Prefix `json:"prefix,omitempty"`
}

type DatabaseVersion struct {
	Version Major `json:"version"`
}

type PerconaVersion struct {
	// +kubebuilder:validation:Enum="8.0.36"
	Version string `json:"version"`
}

type ExternalFormat struct {
	Postgres *DatabaseVersion `json:"postgres,omitempty"`
	Percona  *PerconaVersion  `json:"percona,omitempty"`
	// +kubebuilder:validation:Enum=pg_dump_custom;pg_dump_plain;mysqldump;xbstream;xbcloud
	Format string `json:"format"`
	// +kubebuilder:validation:Enum=gzip
	Compression string `json:"compression,omitempty"`
}

type Checksum struct {
	// +kubebuilder:validation:Enum=sha256
	Algorithm string `json:"algorithm"`
	// +kubebuilder:validation:Pattern=`^[^/]+$`
	Suffix   string `json:"suffix,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.postgres)!=has(self.percona) && has(self.percona)==(self.format in ['xbstream','xbcloud','mysqldump'])"
// +kubebuilder:validation:XValidation:rule="self.format in ['pg_dump_plain','mysqldump'] || !has(self.compression)"
// +kubebuilder:validation:XValidation:rule="!has(self.minAge) || !has(self.maxAge) || duration(self.minAge)<=duration(self.maxAge)"
// +kubebuilder:validation:XValidation:rule="self.format!='xbcloud' || self.match.endsWith('.md5')"
type ExistingBackups struct {
	ExternalFormat `json:",inline"`
	Match          RelativePath `json:"match"`
	MinAge         Duration     `json:"minAge,omitempty"`
	MaxAge         Duration     `json:"maxAge,omitempty"`
	Checksum       *Checksum    `json:"checksum,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.postgres)!=has(self.existingBackups)"
type Source struct {
	Postgres        *Postgres        `json:"postgres,omitempty"`
	ExistingBackups *ExistingBackups `json:"existingBackups,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="(has(self.enabled) && !self.enabled) || has(self.keepWithin) || (has(self.keepLast) && self.keepLast>0) || (has(self.daily) && self.daily>0) || (has(self.weekly) && self.weekly>0) || (has(self.monthly) && self.monthly>0) || (has(self.yearly) && self.yearly>0)"
type Retention struct {
	// +kubebuilder:default=false
	Enabled *bool `json:"enabled,omitempty"`
	// Omission always previews the plan, including for previously stored policies.
	// +kubebuilder:default=true
	DryRun   *bool `json:"dryRun,omitempty"`
	KeepLast Count `json:"keepLast,omitempty"`
	Daily    Count `json:"daily,omitempty"`
	Weekly   Count `json:"weekly,omitempty"`
	Monthly  Count `json:"monthly,omitempty"`
	Yearly   Count `json:"yearly,omitempty"`
	// +kubebuilder:validation:Pattern=`^([1-9][0-9]*d|([0-9]+(ms|s|m|h))+)$`
	// +kubebuilder:validation:XValidation:rule="self.endsWith('d') || duration(self)>duration('0s')"
	KeepWithin                   string `json:"keepWithin,omitempty"`
	KeepLastVerified             *Count `json:"keepLastVerified,omitempty"`
	SuspendOnVerificationFailure *bool  `json:"suspendOnVerificationFailure,omitempty"`
	// +kubebuilder:validation:Minimum=1
	MaxDeletesPerRun *int32 `json:"maxDeletesPerRun,omitempty"`
}

type Execution struct {
	Timeout    Duration                     `json:"timeout,omitempty"`
	Retries    *Count                       `json:"retries,omitempty"`
	RetryDelay Duration                     `json:"retryDelay,omitempty"`
	Resources  *corev1.ResourceRequirements `json:"resources,omitempty"`
}

type Schedule struct {
	Schedule         Name     `json:"schedule,omitempty"`
	RunOnCreate      bool     `json:"runOnCreate,omitempty"`
	StartingDeadline Duration `json:"startingDeadline,omitempty"`
}

type BackupSettings struct {
	Schedule  `json:",inline"`
	Execution `json:",inline"`
}

type EmptyDir struct {
	SizeLimit resource.Quantity `json:"sizeLimit"`
}

type Volume struct {
	StorageClassName string            `json:"storageClassName,omitempty"`
	Size             resource.Quantity `json:"size"`
}

// +kubebuilder:validation:XValidation:rule="has(self.emptyDir)!=has(self.ephemeralVolume)"
type Scratch struct {
	EmptyDir        *EmptyDir `json:"emptyDir,omitempty"`
	EphemeralVolume *Volume   `json:"ephemeralVolume,omitempty"`
}

type VerificationOptions struct {
	Execution    `json:",inline"`
	CheckTimeout Duration `json:"checkTimeout,omitempty"`
	Scratch      *Scratch `json:"scratch,omitempty"`
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=1024
	Checks []Check `json:"checks,omitempty"`
}

// +kubebuilder:validation:MinProperties=1
type RecoveryObjectives struct {
	MaxBackupAge            Duration `json:"maxBackupAge,omitempty"`
	MaxVerificationAge      Duration `json:"maxVerificationAge,omitempty"`
	MaxRestoreDuration      Duration `json:"maxRestoreDuration,omitempty"`
	MaxVerificationDuration Duration `json:"maxVerificationDuration,omitempty"`
}

type AnomalySettings struct {
	Enabled bool `json:"enabled"`
}

type VerificationSettings struct {
	Objectives          *RecoveryObjectives `json:"objectives,omitempty"`
	Anomalies           *AnomalySettings    `json:"anomalies,omitempty"`
	RunnerProfile       Name                `json:"runnerProfile,omitempty"`
	Schedule            `json:",inline"`
	VerificationOptions `json:",inline"`
	Enabled             bool `json:"enabled,omitempty"`
	SkipAlreadyVerified bool `json:"skipAlreadyVerified,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.source.existingBackups) || (!has(self.backup) && !has(self.retention) && has(self.verification) && has(self.verification.enabled) && self.verification.enabled && has(self.verification.schedule))"
// +kubebuilder:validation:XValidation:rule="!has(self.source.existingBackups) || !has(self.verification) || !has(self.verification.checks) || self.verification.checks.all(c,!has(c.dataFreshness) || c.dataFreshness.relativeTo!='BackupTime')",message="external backups have no trusted BackupTime"
// +kubebuilder:validation:XValidation:rule="!has(self.source.existingBackups) || !has(self.source.existingBackups.percona) || !has(self.verification) || !has(self.verification.runnerProfile)",message="runnerProfile requires PostgreSQL"
type BackupPolicySpec struct {
	Source       Source                `json:"source"`
	Storage      Storage               `json:"storage"`
	Backup       *BackupSettings       `json:"backup,omitempty"`
	Verification *VerificationSettings `json:"verification,omitempty"`
	Retention    *Retention            `json:"retention,omitempty"`
	Suspend      bool                  `json:"suspend,omitempty"`
	TimeZone     Name                  `json:"timeZone,omitempty"`
}

type BackupSpec struct {
	PolicyRef   Name         `json:"policyRef"`
	ScheduledAt *metav1.Time `json:"scheduledAt,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="has(self.postgres)!=has(self.percona) && has(self.percona)==(self.format in ['xbstream','xbcloud','mysqldump'])"
// +kubebuilder:validation:XValidation:rule="self.format in ['pg_dump_plain','mysqldump'] || !has(self.compression)"
// +kubebuilder:validation:XValidation:rule="self.format!='xbcloud' || self.path.endsWith('.md5')"
type ArtifactRef struct {
	ExternalFormat `json:",inline"`
	StorageRef     Name         `json:"storageRef"`
	Path           RelativePath `json:"path"`
	VersionID      Name         `json:"versionId,omitempty"`
	SHA256         Digest       `json:"sha256,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.policyRef),has(self.backupRef),has(self.artifact)].filter(x,x).size()==1"
// +kubebuilder:validation:XValidation:rule="!has(self.artifact) || !has(self.checks) || self.checks.all(c,!has(c.dataFreshness) || c.dataFreshness.relativeTo!='BackupTime')",message="external backups have no trusted BackupTime"
type VerificationSpec struct {
	VerificationOptions `json:",inline"`
	PolicyRef           Name         `json:"policyRef,omitempty"`
	BackupRef           Name         `json:"backupRef,omitempty"`
	Artifact            *ArtifactRef `json:"artifact,omitempty"`
}

type Target struct {
	Postgres Connection `json:"postgres"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.policyRef),has(self.backupRef),has(self.artifact)].filter(x,x).size()==1"
// +kubebuilder:validation:XValidation:rule="has(self.policyRef)==has(self.selection)"
// +kubebuilder:validation:XValidation:rule="!has(self.artifact) || (self.artifact.format=='pg_dump_custom' && has(self.artifact.sha256))"
type RestoreSpec struct {
	PolicyRef Name `json:"policyRef,omitempty"`
	// +kubebuilder:validation:Enum=LatestVerified
	Selection string       `json:"selection,omitempty"`
	BackupRef Name         `json:"backupRef,omitempty"`
	Artifact  *ArtifactRef `json:"artifact,omitempty"`
	Target    Target       `json:"target"`
	Timeout   Duration     `json:"timeout,omitempty"`
}

type Schema struct {
	Schema Name `json:"schema"`
}

type Table struct {
	Table QualifiedTable `json:"table"`
}

type Column struct {
	Table  `json:",inline"`
	Column Name `json:"column"`
}

// +kubebuilder:validation:XValidation:rule="has(self.min) || has(self.max)"
// +kubebuilder:validation:XValidation:rule="!has(self.min) || !has(self.max) || self.min<=self.max"
type RowCount struct {
	Table `json:",inline"`
	// +kubebuilder:validation:Minimum=0
	Min *int64 `json:"min,omitempty"`
	// +kubebuilder:validation:Minimum=0
	Max *int64 `json:"max,omitempty"`
}

type Freshness struct {
	Column `json:",inline"`
	MaxAge Duration `json:"maxAge"`
	// +kubebuilder:validation:Enum=BackupTime;VerificationTime
	RelativeTo string `json:"relativeTo"`
}

// +kubebuilder:validation:XValidation:rule="has(self.min) || has(self.max)"
type Size struct {
	Min *resource.Quantity `json:"min,omitempty"`
	Max *resource.Quantity `json:"max,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.bool),has(self.eq),has(self.ne),has(self.gt),has(self.gte),has(self.lt),has(self.lte)].filter(x,x).size()==1"
type Expectation struct {
	Bool *bool  `json:"bool,omitempty"`
	Eq   *int64 `json:"eq,omitempty"`
	Ne   *int64 `json:"ne,omitempty"`
	Gt   *int64 `json:"gt,omitempty"`
	Gte  *int64 `json:"gte,omitempty"`
	Lt   *int64 `json:"lt,omitempty"`
	Lte  *int64 `json:"lte,omitempty"`
}

type SQLCheck struct {
	Query  Name        `json:"query"`
	Expect Expectation `json:"expect"`
}

// +kubebuilder:validation:XValidation:rule="[has(self.schemaExists),has(self.tableExists),has(self.columnExists),has(self.rowCount),has(self.dataFreshness),has(self.databaseSize),has(self.sql)].filter(x,x).size()==1"
type Check struct {
	Name Name `json:"name"`
	// +kubebuilder:validation:Enum=Warning;Error
	Severity      string     `json:"severity,omitempty"`
	Timeout       Duration   `json:"timeout,omitempty"`
	SchemaExists  *Schema    `json:"schemaExists,omitempty"`
	TableExists   *Table     `json:"tableExists,omitempty"`
	ColumnExists  *Column    `json:"columnExists,omitempty"`
	RowCount      *RowCount  `json:"rowCount,omitempty"`
	DataFreshness *Freshness `json:"dataFreshness,omitempty"`
	DatabaseSize  *Size      `json:"databaseSize,omitempty"`
	SQL           *SQLCheck  `json:"sql,omitempty"`
}
