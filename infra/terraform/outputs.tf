output "vpc_id" {
  description = "VPC ID"
  value       = module.vpc.vpc_id
}

output "public_subnet_ids" {
  description = "Public subnet IDs"
  value       = module.vpc.public_subnet_ids
}

output "private_subnet_ids" {
  description = "Private subnet IDs (EKS nodes / RDS)"
  value       = module.vpc.private_subnet_ids
}

output "route53_zone_id" {
  description = "Route53 hosted zone ID"
  value       = module.dns.zone_id
}

output "route53_name_servers" {
  description = "Route53 name servers (set at domain registrar when create_dns_zone = true)"
  value       = module.dns.name_servers
}

output "dns_record_fqdns" {
  description = "Created DNS record FQDNs"
  value       = module.dns.record_fqdns
}

output "rds_endpoint" {
  description = "RDS PostgreSQL endpoint (host:port)"
  value       = module.rds.endpoint
}

output "rds_address" {
  description = "RDS PostgreSQL hostname"
  value       = module.rds.address
}

output "rds_port" {
  description = "RDS PostgreSQL port"
  value       = module.rds.port
}

output "rds_db_name" {
  description = "RDS database name"
  value       = module.rds.db_name
}

output "rds_master_user_secret_arn" {
  description = "Secrets Manager ARN for RDS managed master password (when manage_master_user_password = true)"
  value       = module.rds.master_user_secret_arn
}

output "s3_buckets" {
  description = "S3 bucket details keyed by logical name (bucket_name/bucket_arn/iam_role_arn)"
  value = {
    for k, m in module.s3 : k => {
      bucket_name  = m.bucket_name
      bucket_arn   = m.bucket_arn
      iam_role_arn = m.iam_role_arn
    }
  }
}

output "pg_backup_bucket_name" {
  description = "CNPG barmanObjectStore bucket name"
  value       = module.s3["pg_backup"].bucket_name
}

output "db_backup_bucket_name" {
  description = "Logical backup CronJob bucket name"
  value       = module.s3["db_backup"].bucket_name
}

output "flink_ckpt_bucket_name" {
  description = "Flink checkpoint/savepoint bucket name"
  value       = module.s3["flink_ckpt"].bucket_name
}

output "flink_ha_bucket_name" {
  description = "Flink HA storageDir bucket name"
  value       = module.s3["flink_ha"].bucket_name
}
