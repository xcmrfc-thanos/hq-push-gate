variable "zone_name" {
  description = "Route53 hosted zone name (apex domain)"
  type        = string
}

variable "create_zone" {
  description = "Create a new hosted zone (false reuses zone_id)"
  type        = bool
  default     = true
}

variable "zone_id" {
  description = "Existing hosted zone ID when create_zone = false"
  type        = string
  default     = ""
}

variable "records" {
  description = "DNS records keyed by logical name"
  type = map(object({
    name    = string
    type    = string
    ttl     = optional(number, 300)
    records = list(string)
  }))
  default = {}
}

variable "tags" {
  description = "Resource tags"
  type        = map(string)
  default     = {}
}
