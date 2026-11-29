#include "../src/shapes.h"
#include <cassert>

void test_total_adds() {
    Circle c; Square s;
    assert(total(c, s) > 0);
    helper();
}

int main() { test_total_adds(); return 0; }
