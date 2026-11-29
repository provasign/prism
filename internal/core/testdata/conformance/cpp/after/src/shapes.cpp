#include "shapes.h"

double Circle::area(double scale) const { return 3.14 * scale; }
double Square::area() const { return 1.0; }

double total(const Shape& a, const Shape& b) { return a.area() + b.area(); }
