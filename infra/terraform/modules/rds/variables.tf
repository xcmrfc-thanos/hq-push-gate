variable "name_prefix" {
  description = "Name prefix for shared resources (subnet group, security group)"
  type        = string
}

variable "identifier" {
  description = "RDS instance identifier"
  type        = string
}

variable "environment" {
  description = "Environment name"
  type        = string
}

variable "vpc_id" {
  description = "VPC ID"
  type        = string
}

variable "subnet_ids" {
  description = "Private subnet IDs for DB subnet group"
  type        = list(string)
}

variable "allowed_cidr_blocks" {
  description = "CIDR blocks allowed to connect to PostgreSQL"
  type        = list(string)
}

variable "instance_class" {
  description = "RDS instance class"
  type        = string
}

variable "engine_version" {
  description = "PostgreSQL engine version"
  type        = string
}

variable "parameter_group_family" {
  description = "DB parameter group family"
  type        = string
}

variable "allocated_storage" {
  description = "Initial storage GiB"
  type        = number
}

variable "max_allocated_storage" {
  description = "Max autoscaled storage GiB"
  type        = number
}

variable "multi_az" {
  description = "Multi-AZ deployment"
  type        = bool
  default     = true
}

variable "backup_retention_period" {
  description = "Automated backup retention days"
  type        = number
  default     = 14
}

variable "deletion_protection" {
  description = "Enable deletion protection"
  type        = bool
  default     = true
}

variable "skip_final_snapshot" {
  description = "Skip final snapshot on destroy"
  type        = bool
  default     = false
}

variable "kms_key_arn" {
  description = "Optional KMS key ARN for encryption"
  type        = string
  default     = null
}

variable "db_name" {
  description = "Initial database name"
  type        = string
  default     = "hqpush"
}

variable "username" {
  description = "Master username"
  type        = string
  default     = "hqpush"
}

variable "port" {
  description = "PostgreSQL port"
  type        = number
  default     = 5432
}

variable "manage_master_user_password" {
  description = "Let AWS Secrets Manager manage the master password"
  type        = bool
  default     = true
}

variable "tags" {
  description = "Resource tags"
  type        = map(string)
  default     = {}
}
