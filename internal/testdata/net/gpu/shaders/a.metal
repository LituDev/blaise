#include <metal_stdlib>
using namespace metal;
struct In { float2 at [[attribute(0)]]; float4 color [[attribute(1)]]; float2 place [[attribute(2)]]; };
struct Mid { float4 at [[position]]; float4 color; float2 uv; };
vertex Mid vertex_main(In in [[stage_in]], constant float4& size [[buffer(0)]]) {
  return {float4(in.at * size.xy + in.place, 0.5, 1), in.color, in.at};
}
fragment float4 fragment_main(Mid in [[stage_in]], texture2d<float> t [[texture(0)]], sampler s [[sampler(0)]]) {
  return in.color * t.sample(s, in.uv);
}
