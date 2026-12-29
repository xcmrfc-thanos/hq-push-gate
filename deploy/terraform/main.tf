locals {
  name_prefix = "${var.project}-${var.environment}"
  common_tags = merge(var.common_tags, {
    project     = var.project
    environment = var.environment
    managed_by  = "terraform"
  })

  # 与 K8s 清单中的桶名/前缀保持一致（30-jobs/backup.yaml、40-stateful/operators-cr.yaml、FlinkDeployment）
  s3_buckets = {
    pg_backup = {
      bucket_name     = var.s3_pg_backup_bucket_name
      purpose         = "pg-backup"
      lifecycle_days  = var.backup_retention_days
      noncurrent_days = 7
      oidc_subjects   = ["system:serviceaccount:ns-infra:pg-hq", "system:serviceaccount:ns-infra:backup", "system:serviceaccount:ns-infra:default"]
    }
    db_backup = {
      bucket_name    = var.s3_db_backup_bucket_name
      purpose        = "db-backup"
      lifecycle_days = var.backup_retention_days
      noncurrent_days = 7
      oidc_subjects  = ["system:serviceaccount:ns-infra:backup", "system:serviceaccount:ns-infra:default"]
    }
    flink_ckpt = {
      bucket_name    = var.s3_flink_ckpt_bucket_name
      purpose        = "flink-ckpt"
      lifecycle_days = var.flink_ckpt_retention_days
      noncurrent_days = 7
      oidc_subjects  = ["system:serviceaccount:ns-realtime:flink"]
    }
    flink_ha = {
      bucket_name    = var.s3_flink_ha_bucket_name
      purpose        = "flink-ha"
      lifecycle_days = 0
      noncurrent_days = 7
      oidc_subjects  = ["system:serviceaccount:ns-realtime:flink"]
    }
  }

  # DNS 记录与 50-edge/cert-manager.yaml 的 4 个 TLS SAN 对齐：apex / api / status / ws
  # apex（hqpush.example.com）遵循 Route53 规范使用 A Alias（需同时配置 apisix_lb_zone_id）
  dns_records = var.apisix_lb_dns_name == "" ? {} : merge(
    var.apisix_lb_zone_id == "" ? {} : {
      apex = {
        name = var.domain_name
        type = "A"
        alias = {
          name                   = var.apisix_lb_dns_name
          zone_id                = var.apisix_lb_zone_id
          evaluate_target_health = true
        }
      }
    },
    {
      api = {
        name    = var.api_domain_name
        type    = "CNAME"
        ttl     = 300
        records = [var.apisix_lb_dns_name]
      }
      status = {
        name    = var.status_domain_name
        type    = "CNAME"
        ttl     = 300
        records = [var.apisix_lb_dns_name]
      }
      ws = {
        name    = var.ws_domain_name
        type    = "CNAME"
        ttl     = 300
        records = [var.apisix_lb_dns_name]
      }
    }
  )
}

module "vpc" {
  source = "./modules/vpc"

  name                 = "${local.name_prefix}-vpc"
  cidr                 = var.vpc_cidr
  availability_zones   = var.availability_zones
  public_subnet_cidrs  = var.public_subnet_cidrs
  private_subnet_cidrs = var.private_subnet_cidrs
  enable_nat_gateway   = var.enable_nat_gateway
  multi_az_nat_gateway = var.multi_az_nat_gateway
  tags                 = local.common_tags
}

module "dns" {
  source = "./modules/dns"

  zone_name   = var.domain_name
  create_zone = var.create_dns_zone
  zone_id     = var.route53_zone_id
  records     = local.dns_records
  tags        = local.common_tags
}

module "rds" {
  source = "./modules/rds"

  name_prefix                   = local.name_prefix
  identifier                    = var.rds_identifier
  environment                   = var.environment
  vpc_id                        = module.vpc.vpc_id
  subnet_ids                    = module.vpc.private_subnet_ids
  allowed_cidr_blocks           = [var.vpc_cidr]
  instance_class                = var.rds_instance_class
  engine_version                = var.rds_engine_version
  parameter_group_family        = var.rds_parameter_group_family
  allocated_storage             = var.rds_allocated_storage
  max_allocated_storage         = var.rds_max_allocated_storage
  multi_az                      = var.rds_multi_az
  backup_retention_period       = var.rds_backup_retention_days
  deletion_protection           = var.rds_deletion_protection
  skip_final_snapshot           = var.rds_skip_final_snapshot
  kms_key_arn                   = var.rds_kms_key_arn
  db_name                       = var.db_name
  username                      = var.db_username
  port                          = var.db_port
  manage_master_user_password   = var.rds_manage_master_user_password
  tags                          = local.common_tags
}

module "s3" {
  for_each = local.s3_buckets

  source = "./modules/s3"

  bucket_name                       = each.value.bucket_name
  purpose                           = each.value.purpose
  lifecycle_days                    = each.value.lifecycle_days
  noncurrent_version_expiration_days = each.value.noncurrent_days
  kms_key_arn                       = var.s3_kms_key_arn
  force_destroy                     = var.s3_force_destroy
  allowed_principals                = var.s3_allowed_principals
  enable_iam_role                   = var.enable_s3_iam_roles
  oidc_provider_arn                 = var.oidc_provider_arn
  oidc_provider_url                 = var.oidc_provider_url
  oidc_subjects                     = each.value.oidc_subjects
  tags                              = local.common_tags
}
