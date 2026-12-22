variable "bucket_name" {
  description = "Globally unique S3 bucket name"
  type        = string
}

variable "purpose" {
  description = "Bucket purpose tag (pg-backup/db-backup/flink-ckpt/flink-ha)"
  type        = string
}

variable "lifecycle_days" {
  description = "Object expiration in days (0 disables expiration)"
  type        = number
  default     = 0
}

variable "noncurrent_version_expiration_days" {
  description = "Noncurrent version expiration in days (0 disables)"
  type        = number
  default     = 7
}

variable "kms_key_arn" {
  description = "Optional KMS key ARN (default SSE-S3 AES256)"
  type        = string
  default     = null
}

variable "force_destroy" {
  description = "Allow destroying non-empty bucket"
  type        = bool
  default     = false
}

variable "allowed_principals" {
  description = "Optional AWS principal ARNs granted bucket access"
  type        = list(string)
  default     = []
}

variable "enable_iam_role" {
  description = "Create IRSA IAM role for workload service accounts"
  type        = bool
  default     = false
}

variable "oidc_provider_arn" {
  description = "EKS OIDC provider ARN"
  type        = string
  default     = ""
}

variable "oidc_provider_url" {
  description = "EKS OIDC issuer URL without scheme"
  type        = string
  default     = ""
}

variable "oidc_subjects" {
  description = "Kubernetes service account subjects allowed to assume the role (system:serviceaccount:<ns>:<sa>)"
  type        = list(string)
  default     = []
}

variable "tags" {
  description = "Resource tags"
  type        = map(string)
  default     = {}
}
