// Structs as a game library has them: in one another, and with arrays.
struct v3 {
  float x, y, z;
};
enum projection { FLAT, DEEP };
struct camera {
  v3 position, target;
  float viewMatrix[2][2];
  projection kind;
};
struct vertex {
  v3 at;
  unsigned char color[4];
};

inline void camera_move(camera* c, float by) {
  c->position.x += by;
  c->viewMatrix[1][0] += by;
  c->kind = DEEP;
}
inline camera camera_new() { return camera{{1, 2, 3}, {4, 5, 6}, {{1, 0}, {0, 1}}, FLAT}; }
inline float scene_sum(const vertex* v, int n) {
  float s = 0;
  for (int i = 0; i < n; ++i) s += v[i].at.x + v[i].at.z * 10 + v[i].color[3] * 100;
  return s;
}
