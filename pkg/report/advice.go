package report

// Advice maps bounded reason codes to static text. Never display raw tool stderr.
func Advice(reason string) string {
	switch reason {
	case "MissingCheckSummary":
		return "The original operation reported success without a check summary. Reverify before relying on it."
	case "NoMatchingArtifact":
		return "Check the bucket, object key, version and selection filters. No matching backup was found."
	case "MissingExtension":
		return "Check the extension and major version in the approved PostgreSQL runner profile."
	case "MissingRole":
		return "Check role references in policies, functions and grants. Owners and ACLs are outside the restore scope."
	case "PermissionDenied", "AuthenticationFailed":
		return "Check the database credentials and required permissions."
	case "ScratchSpaceExceeded", "InsufficientScratchSpace", "InsufficientTemporarySpace":
		return "Allow space for the archive, expanded data, WAL and temporary files."
	case "VersionMismatch", "RunnerProfileUnavailable":
		return "Check the configured image for this engine and major version."
	case "ChecksChanged":
		return "Run verification again with the current policy before automatic selection."
	case "ChecksumMismatch", "ArtifactChanged":
		return "Confirm the exact object version and trusted checksum before retrying."
	case "DeadlineExceeded", "NetworkTimeout":
		return "Check the failed stage and network or resource limits before increasing the timeout."
	case "AccessDenied", "StorageAccessDenied":
		return "Check access to the bucket prefix and selected object version."
	case "OutcomeUnknown":
		return "Inspect the target before attempting any further restore."
	}
	return ""
}
