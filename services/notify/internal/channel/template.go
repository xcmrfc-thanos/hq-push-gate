// Package channel 模板渲染器（docs/14 P3-2）：无代码执行风险的确定性变量替换。
package channel

import "strings"

// RenderTemplate 将 {{key}} 占位符替换为对应变量值；未识别占位符原样保留，绝不执行脚本。
func RenderTemplate(tmpl string, vars map[string]string) string {
	if tmpl == "" || len(vars) == 0 {
		return tmpl
	}
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}
