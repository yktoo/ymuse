/*
 *   Copyright 2026 Dmitry Kann
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package config

import (
	"html/template"
	"path"

	"github.com/yktoo/ymuse/internal/util"
)

// ParsePlayerTitleTemplate compiles the given player title template (see Config.PlayerTitleTemplate), making the
// template functions available to it. The template produces Pango markup, so track attribute values are escaped
func ParsePlayerTitleTemplate(text string) (*template.Template, error) {
	return template.New("playerTitle").
		Funcs(template.FuncMap{
			"default":  util.Default,
			"dirname":  path.Dir,
			"basename": path.Base,
		}).
		Parse(text)
}
