cbuffer View : register(b0, space1) {
  column_major float4x4 to_screen;
  column_major float4x4 to_sun;
};

struct In {
  float3 at : TEXCOORD0;
  float3 normal : TEXCOORD1;
  float3 place : TEXCOORD2;
  float3 size : TEXCOORD3;
  float3 color : TEXCOORD4;
  float3 turn : TEXCOORD5;  // about y, about z, and how much it shines itself
};

struct Mid {
  float3 world : TEXCOORD0;
  float3 normal : TEXCOORD1;
  float3 color : TEXCOORD2;
  float glow : TEXCOORD3;
  float4 sun : TEXCOORD4;
  float4 screen : SV_Position;
};

float3 turned(float3 p, float3 t) {
  float cz = cos(t.y), sz = sin(t.y), cy = cos(t.x), sy = sin(t.x);
  p = float3(cz * p.x - sz * p.y, sz * p.x + cz * p.y, p.z);
  return float3(cy * p.x + sy * p.z, p.y, cy * p.z - sy * p.x);
}

Mid vertex_main(In v) {
  Mid o;
  o.world = turned(v.at * v.size, v.turn) + v.place;
  o.normal = turned(v.normal, v.turn);
  o.color = v.color;
  o.glow = v.turn.z;
  o.screen = mul(to_screen, float4(o.world, 1));
  o.sun = mul(to_sun, float4(o.world, 1));
  return o;
}
