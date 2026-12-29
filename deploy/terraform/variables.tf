variable "project" {
  description = "Project name used in resource names and tags"
  type        = string
  default     = "hq-push-gate"
}

variable "environment" {
  description = "Environment name (staging/prod)"
  type        = string
  default     = "staging"
}

variable "aws_region" {
  description = "AWS region"
  type        = string
  default     = "ap-northeast-1"
}

variable "common_tags" {
  description = "Additional cost/ownership tags"
  type        = map(string)
  default = {
    team        = "platform"
    cost-center = "hq-push-gate"
  }
}

# ---- VPC ----
variable "vpc_cidr" {
  description = "CIDR block for the VPC"
  type        = string
  default     = "10.20.0.0/16"
}

variable "availability_zones" {
  description = "Availability zones (must match public/private subnet CIDR lengths)"
  type        = list(string)
  default     = ["ap-northeast-1a", "ap-northeast-1c", "ap-northeast-1d"]
}

variable "public_subnet_cidrs" {
  description = "Public subnet CIDRs (one per AZ)"
  type        = list(string)
  default     = ["10.20.0.0/20", "10.20.16.0/20", "10.20.32.0/20"]

  validation {
    condition     = length(var.public_subnet_cidrs) == length(var.availability_zones)
    error_message = "public_subnet_cidrs must have one entry per availability zone."
  }
}

variable "private_subnet_cidrs" {
  description = "Private subnet CIDRs (one per AZ)"
  type        = list(string)
  default     = ["10.20.48.0/20", "10.20.64.0/20", "10.20.80.0/20"]

  validation {
    condition     = length(var.private_subnet_cidrs) == length(var.availability_zones)
    error_message = "private_subnet_cidrs must have one entry per availability zone."
  }
}

variable "enable_nat_gateway" {
  description = "Create NAT gateway(s) for private subnet egress (images/updates)"
  type        = bool
  default     = true
}

variable "multi_az_nat_gateway" {
  description = "Create one NAT gateway per AZ for cross-AZ HA (recommended true in prod, false in staging)"
  type        = bool
  default     = false
}

# ---- DNS ----
variable "domain_name" {
  description = "Apex domain managed in Route53 (placeholder; replace at deploy time)"
  type        = string
  default     = "hqpush.example.com"
}

variable "api_domain_name" {
  description = "Public API/Web domain (APISIX TLS SAN)"
  type        = string
  default     = "api.hqpush.example.com"
}

variable "status_domain_name" {
  description = "Public status page domain (APISIX TLS SAN)"
  type        = string
  default     = "status.hqpush.example.com"
}

variable "ws_domain_name" {
  description = "Public WebSocket domain (APISIX TLS SAN)"
  type        = string
  default     = "ws.hqpush.example.com"
}

variable "create_dns_zone" {
  description = "Create a new Route53 hosted zone (set false and provide route53_zone_id to reuse existing)"
  type        = bool
  default     = true
}

variable "route53_zone_id" {
  description = "Existing Route53 hosted zone ID when create_dns_zone = false"
  type        = string
  default     = ""
}

variable "apisix_lb_dns_name" {
  description = "DNS name of the APISIX LoadBalancer; empty disables record creation"
  type        = string
  default     = ""
}

variable "apisix_lb_zone_id" {
  description = "Route53 hosted zone ID of the APISIX AWS LoadBalancer (enables apex A Alias record for domain_name)"
  type        = string
  default     = ""
}

# ---- RDS PostgreSQL 18 ----
variable "rds_identifier" {
  description = "RDS instance identifier"
  type        = string
  default     = "hq-pg"
}

variable "rds_instance_class" {
  description = "RDS instance class"
  type        = string
  default     = "db.m7g.large"
}

variable "rds_engine_version" {
  description = "PostgreSQL engine version (verify availability in region; app baseline is PG 18)"
  type        = string
  default     = "18"
}

variable "rds_parameter_group_family" {
  description = "DB parameter group family (e.g. postgres18; verify supported family in region)"
  type        = string
  default     = "postgres18"
}

variable "rds_allocated_storage" {
  description = "Initial RDS storage in GiB"
  type        = number
  default     = 200
}

variable "rds_max_allocated_storage" {
  description = "RDS storage autoscaling max GiB"
  type        = number
  default     = 1000
}

variable "rds_multi_az" {
  description = "Enable Multi-AZ for RDS"
  type        = bool
  default     = true
}

variable "rds_backup_retention_days" {
  description = "Automated backup retention in days (>= 14; PITR window)"
  type        = number
  default     = 14
}

variable "rds_deletion_protection" {
  description = "Protect RDS from accidental deletion"
  type        = bool
  default     = true
}

variable "rds_skip_final_snapshot" {
  description = "Skip final snapshot on destroy (keep false for prod)"
  type        = bool
  default     = false
}

variable "rds_kms_key_arn" {
  description = "Optional KMS key ARN for RDS storage/Performance Insights encryption"
  type        = string
  default     = null
}

variable "db_name" {
  description = "Application database name"
  type        = string
  default     = "hqpush"
}

variable "db_username" {
  description = "Application database master username"
  type        = string
  default     = "hqpush"
}

variable "db_port" {
  description = "PostgreSQL port"
  type        = number
  default     = 5432
}

variable "rds_manage_master_user_password" {
  description = "Use AWS Secrets Manager managed master password (recommended; avoids password in tfvars/state)"
  type        = bool
  default     = true
}

# ---- S3 ----
variable "s3_pg_backup_bucket_name" {
  description = "S3 bucket for CloudNativePG barmanObjectStore backups/WAL (matches operators-cr.yaml)"
  type        = string
  default     = "hq-pg-backup"
}

variable "s3_db_backup_bucket_name" {
  description = "S3 bucket for logical pg_dump backup CronJob (matches 30-jobs/backup.yaml)"
  type        = string
  default     = "hq-db-backup"
}

variable "s3_flink_ckpt_bucket_name" {
  description = "S3 bucket for Flink checkpoints/savepoints"
  type        = string
  default     = "hq-flink-ckpt"
}

variable "s3_flink_ha_bucket_name" {
  description = "S3 bucket for Flink HA metadata storageDir"
  type        = string
  default     = "hq-flink-ha"
}

variable "backup_retention_days" {
  description = "Object lifecycle retention in days for backup buckets"
  type        = number
  default     = 14
}

variable "flink_ckpt_retention_days" {
  description = "Object lifecycle retention in days for Flink checkpoint bucket (0 disables expiration)"
  type        = number
  default     = 0
}

variable "s3_kms_key_arn" {
  description = "Optional KMS key ARN for S3 server-side encryption (default SSE-S3 AES256)"
  type        = string
  default     = null
}

variable "s3_force_destroy" {
  description = "Allow destroying non-empty S3 buckets (keep false for prod)"
  type        = bool
  default     = false
}

variable "s3_allowed_principals" {
  description = "Optional AWS principal ARNs allowed to access backup buckets (leave empty to rely on IAM policies/IRSA)"
  type        = list(string)
  default     = []
}

variable "enable_s3_iam_roles" {
  description = "Create IRSA roles for backup/Flink service accounts (requires oidc_provider_arn)"
  type        = bool
  default     = false
}

variable "oidc_provider_arn" {
  description = "EKS OIDC provider ARN for IRSA role trust policy"
  type        = string
  default     = ""
}

variable "oidc_provider_url" {
  description = "EKS OIDC issuer URL without scheme (e.g. https://oidc.eks... -> oidc.eks...) for IRSA conditions"
  type        = string
  default     = ""
}
