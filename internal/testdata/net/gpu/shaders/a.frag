#version 450
layout(set = 2, binding = 0) uniform sampler2D t;
layout(location = 0) in vec4 tint;
layout(location = 1) in vec2 uv;
layout(location = 0) out vec4 seen;
void main() { seen = tint * texture(t, uv); }
