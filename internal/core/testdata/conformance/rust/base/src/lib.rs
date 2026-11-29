pub trait Shape {
    fn area(&self) -> f64;
}

pub struct Circle;
pub struct Square;

impl Shape for Circle {
    fn area(&self) -> f64 { 3.14 }
}

impl Shape for Square {
    fn area(&self) -> f64 { 1.0 }
}

pub fn total(a: &dyn Shape, b: &dyn Shape) -> f64 { a.area() + b.area() }

pub fn helper() -> i32 { 1 }
