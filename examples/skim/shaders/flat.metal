#include <metal_stdlib>
using namespace metal;

// For what keeps only how near it is, and for what needs no light.
struct Mid {
  float4 screen [[position]];
  float3 world;
  float3 normal;
  float3 color;
  float glow;
  float4 sun;
};

fragment void fragment_main(Mid in [[stage_in]]) {}
