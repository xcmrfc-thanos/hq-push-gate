terraform {
  required_version = ">= 1.6.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }

  # 远端 state 骨架（使用前取消注释并替换 bucket/key/region；配合 S3 + DynamoDB 锁）：
  # backend "s3" {
  #   bucket         = "REPLACE_WITH_TFSTATE_BUCKET"
  #   key            = "hq-push-gate/prod/terraform.tfstate"
  #   region         = "ap-northeast-1"
  #   dynamodb_table = "hq-push-gate-tflock"
  #   encrypt        = true
  # }
}

provider "aws" {
  region = var.aws_region

  default_tags {
    tags = local.common_tags
  }
}
